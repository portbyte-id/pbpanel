package analytics

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/portbyte-id/server-panel/internal/metrics"
	"github.com/portbyte-id/server-panel/internal/wafmon"
)

// BackfillResult says what an import did.
type BackfillResult struct {
	Files   int `json:"files"`
	Lines   int `json:"lines"`
	Days    int `json:"days"`
	Skipped int `json:"skipped_days"`
}

// rotatedLog is one rotated access log of a site: `<domain>.access.log.<N>` or
// `<domain>.access.log.<N>.gz`. A larger N is older.
type rotatedLog struct {
	n    int
	path string
	gz   bool
}

// rotatedLogs lists a site's rotated access logs, oldest first. When a plain and a
// gzipped copy of the same number exist the plain one wins.
func rotatedLogs(dir, domain string) ([]rotatedLog, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	prefix := domain + ".access.log."
	byN := map[int]rotatedLog{}
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := strings.TrimPrefix(name, prefix)
		gz := strings.HasSuffix(rest, ".gz")
		rest = strings.TrimSuffix(rest, ".gz")
		n, err := strconv.Atoi(rest)
		if err != nil || n <= 0 {
			continue
		}
		cur, seen := byN[n]
		if seen && !cur.gz {
			continue // the plain copy wins
		}
		byN[n] = rotatedLog{n: n, path: filepath.Join(dir, name), gz: gz}
	}
	out := make([]rotatedLog, 0, len(byN))
	for _, l := range byN {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].n > out[j].n })
	return out, nil
}

// Backfill counts the rotated access logs of a site into the days before today
// (plan D8). Days that already have rows are left alone, so a second run adds
// nothing. Each historic day gets its own random salt, which is discarded when the
// day is written. Logs are read oldest first, and a day is written once the logs
// have moved past it. Days older than MaxRangeDays are not read. The live day is
// never touched: the collector counts it.
func (a *Aggregator) Backfill(ctx context.Context, domain, logDir string, progress func(done, total int)) (BackfillResult, error) {
	var res BackfillResult
	if !wafmon.ValidDomain(domain) {
		return res, ErrBadRange
	}
	logs, err := rotatedLogs(logDir, domain)
	if err != nil {
		return res, fmt.Errorf("analytics: list the logs: %w", err)
	}
	res.Files = len(logs)
	if progress != nil {
		progress(0, len(logs))
	}
	id, err := a.o.DB.KeyID(ctx, metrics.KindSite, domain)
	if err != nil {
		return res, fmt.Errorf("analytics: site key: %w", err)
	}
	rules := a.backfillRules(domain)
	today := a.o.Now().In(a.loc).Format(dayLayout)
	oldest := a.o.Now().In(a.loc).AddDate(0, 0, -(MaxRangeDays - 1)).Format(dayLayout)

	accs := map[string]*dayAcc{}
	skip := map[string]bool{}
	for i, l := range logs {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		newest, n, err := a.readLog(ctx, l, id, rules, today, oldest, accs, skip)
		res.Lines += n
		if err != nil {
			return res, err
		}
		// Every day older than the newest day of this log is complete: later logs
		// only hold later lines.
		for day, acc := range accs {
			if day < newest {
				if err := a.writeHistoric(ctx, acc); err != nil {
					return res, err
				}
				res.Days++
				delete(accs, day)
			}
		}
		if progress != nil {
			progress(i+1, len(logs))
		}
	}
	for day, acc := range accs {
		if err := a.writeHistoric(ctx, acc); err != nil {
			return res, err
		}
		res.Days++
		delete(accs, day)
	}
	res.Skipped = len(skip)
	return res, nil
}

// readLog counts one log into the day accumulators. It returns the newest day it
// saw and how many lines it read.
func (a *Aggregator) readLog(ctx context.Context, l rotatedLog, id int64, rules Rules, today, oldest string,
	accs map[string]*dayAcc, skip map[string]bool) (string, int, error) {
	f, err := os.Open(l.path)
	if err != nil {
		return "", 0, fmt.Errorf("analytics: open %s: %w", filepath.Base(l.path), err)
	}
	defer func() { _ = f.Close() }()
	var src io.Reader = f
	if l.gz {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return "", 0, fmt.Errorf("analytics: gunzip %s: %w", filepath.Base(l.path), err)
		}
		defer func() { _ = gz.Close() }()
		src = gz
	}
	sc := bufio.NewScanner(src)
	sc.Buffer(make([]byte, 0, 64<<10), wafmon.MaxLine)
	var newest string
	var lines int
	for sc.Scan() {
		if lines%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return newest, lines, err
			}
		}
		r, ok := wafmon.ParseAccess(sc.Text())
		if !ok || r.Time.IsZero() {
			continue
		}
		lines++
		day := r.Time.In(a.loc).Format(dayLayout)
		if day >= today || day < oldest || skip[day] {
			continue
		}
		newest = max(newest, day)
		acc, ok := accs[day]
		if !ok {
			exists, err := a.dayExists(ctx, id, day)
			if err != nil {
				return newest, lines, err
			}
			if exists {
				skip[day] = true
				continue
			}
			salt := make([]byte, saltBytes)
			if _, err := rand.Read(salt); err != nil {
				return newest, lines, fmt.Errorf("analytics: salt: %w", err)
			}
			acc = newDayAcc(id, day, salt)
			accs[day] = acc
		}
		acc.add(rules, r)
	}
	if err := sc.Err(); err != nil {
		return newest, lines, fmt.Errorf("analytics: read %s: %w", filepath.Base(l.path), err)
	}
	return newest, lines, nil
}

func (a *Aggregator) dayExists(ctx context.Context, id int64, day string) (bool, error) {
	var one int
	err := a.o.DB.SQL().QueryRowContext(ctx, `SELECT 1 FROM an_day WHERE site = ? AND day = ? LIMIT 1`, id, day).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// writeHistoric stores a finished historic day. It never replaces a row, so a day
// the live path or an earlier import wrote keeps its values.
func (a *Aggregator) writeHistoric(ctx context.Context, acc *dayAcc) error {
	return a.o.DB.Tx(ctx, func(tx *sql.Tx) error {
		for k, c := range acc.cells {
			var blob any
			if c.hll != nil {
				blob = c.hll.Marshal()
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO an_day
				(day, site, dim, value, views, requests, bytes, hll) VALUES (?,?,?,?,?,?,?,?)`,
				acc.day, acc.site, k.dim, k.value, c.views, c.requests, c.bytes, blob); err != nil {
				return fmt.Errorf("analytics: write %s: %w", acc.day, err)
			}
		}
		return nil
	})
}

// backfillRules are the counting rules of the site, read under the lock.
func (a *Aggregator) backfillRules(domain string) Rules {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.rulesLocked(domain)
}
