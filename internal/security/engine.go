package security

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/portbyte-id/server-panel/internal/notify"
	"github.com/portbyte-id/server-panel/internal/store"
)

const (
	statusOpen     = "open"
	statusResolved = "resolved"

	retention       = 365 * 24 * time.Hour
	maxEvidence     = 32
	maxEvidenceLine = 400
	maxReason       = 500
)

// Engine runs scanners and keeps their findings.
type Engine struct {
	st       *store.Store
	scanners map[Family]Scanner
	notify   notify.Emitter
	now      func() time.Time
	logger   *slog.Logger

	running sync.Mutex // held for the length of a scan
}

// EngineOptions configures New. Store and Scanners are required.
type EngineOptions struct {
	Store    *store.Store
	Scanners []Scanner
	Notify   notify.Emitter
	Now      func() time.Time
	Logger   *slog.Logger
}

// NewEngine returns an engine over the given scanners.
func NewEngine(o EngineOptions) *Engine {
	e := &Engine{st: o.Store, scanners: map[Family]Scanner{}, notify: notify.Or(o.Notify), now: o.Now, logger: o.Logger}
	if e.now == nil {
		e.now = time.Now
	}
	if e.logger == nil {
		e.logger = slog.Default()
	}
	for _, s := range o.Scanners {
		e.scanners[s.Family()] = s
	}
	return e
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func parseStamp(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func stampPtr(s string) *time.Time {
	if s == "" {
		return nil
	}
	t := parseStamp(s)
	return &t
}

// Scanning reports whether a scan is running.
func (e *Engine) Scanning() bool {
	if e.running.TryLock() {
		e.running.Unlock()
		return false
	}
	return true
}

// Run scans the named families (all of them when none is named), reconciles the
// findings and records the run. A family that fails is noted in the run and
// reported in the error; the others are still scanned.
func (e *Engine) Run(ctx context.Context, trigger string, families []Family, progress func(string)) error {
	if !e.running.TryLock() {
		return ErrBusy
	}
	defer e.running.Unlock()
	return e.run(ctx, trigger, families, progress)
}

// Rescan is Run for the follow-up of a fix: it waits for a running scan instead
// of refusing.
func (e *Engine) Rescan(ctx context.Context, families []Family, progress func(string)) error {
	e.running.Lock()
	defer e.running.Unlock()
	return e.run(ctx, "fix", families, progress)
}

func (e *Engine) run(ctx context.Context, trigger string, families []Family, progress func(string)) error {
	if progress == nil {
		progress = func(string) {}
	}
	if len(families) == 0 {
		families = Families
	}
	for _, f := range families {
		if !slices.Contains(Families, f) {
			return fmt.Errorf("%w: unknown family %q", ErrInvalid, f)
		}
	}
	names := make([]string, len(families))
	for i, f := range families {
		names[i] = string(f)
	}
	res, err := e.st.DB().ExecContext(ctx, `INSERT INTO security_runs (trigger, families, started_at) VALUES (?, ?, ?)`,
		trigger, strings.Join(names, ","), stamp(e.now()))
	if err != nil {
		return fmt.Errorf("security: record the run: %w", err)
	}
	runID, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if err := e.expireAccepts(ctx); err != nil {
		return err
	}

	failed := map[Family]string{}
	for _, fam := range families {
		sc, ok := e.scanners[fam]
		if !ok {
			failed[fam] = "not available on this host"
			continue
		}
		progress("Checking " + string(fam))
		out, err := sc.Scan(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			failed[fam] = err.Error()
			progress("  failed: " + err.Error())
			continue
		}
		for _, n := range out.Notes {
			progress("  " + n)
		}
		ch, err := e.reconcile(ctx, fam, out)
		if err != nil {
			failed[fam] = err.Error()
			continue
		}
		progress(fmt.Sprintf("  %d finding(s), %d new, %d resolved", len(out.Findings), len(ch.opened), len(ch.resolved)))
		e.announce(ctx, ch)
	}

	open, err := e.findings(ctx, `WHERE status = 'open'`)
	if err != nil {
		return err
	}
	body, err := json.Marshal(failed)
	if err != nil {
		return err
	}
	if _, err := e.st.DB().ExecContext(ctx, `UPDATE security_runs SET finished_at = ?, score = ?, errors = ? WHERE id = ?`,
		stamp(e.now()), Score(open), string(body), runID); err != nil {
		return fmt.Errorf("security: finish the run: %w", err)
	}
	if err := e.trim(ctx); err != nil {
		e.logger.Warn("security: trim history", "error", err)
	}
	progress(fmt.Sprintf("Score %d", Score(open)))
	if len(failed) > 0 {
		var parts []string
		for _, f := range families {
			if m, ok := failed[f]; ok {
				parts = append(parts, string(f)+": "+m)
			}
		}
		return errors.New("security: " + strings.Join(parts, "; "))
	}
	return nil
}

type changes struct {
	opened   []Finding // new or reopened
	resolved []Finding
}

func clipEvidence(lines []string) []string {
	if len(lines) > maxEvidence {
		lines = append(slices.Clone(lines[:maxEvidence-1]), fmt.Sprintf("and %d more", len(lines)-maxEvidence+1))
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		if len(l) > maxEvidenceLine {
			l = strings.ToValidUTF8(l[:maxEvidenceLine], "") + "…"
		}
		out[i] = l
	}
	return out
}

// reconcile makes the stored findings of one family match what was just found.
func (e *Engine) reconcile(ctx context.Context, fam Family, out Result) (changes, error) {
	var ch changes
	now := stamp(e.now())
	err := e.st.WithTx(ctx, func(tx *sql.Tx) error {
		ch = changes{}
		have := map[[2]string]Finding{}
		rows, err := tx.QueryContext(ctx, `SELECT id, check_id, target, severity, status, title FROM security_findings WHERE family = ?`, fam)
		if err != nil {
			return err
		}
		for rows.Next() {
			f := Finding{Family: fam}
			if err := rows.Scan(&f.ID, &f.Check, &f.Target, &f.Severity, &f.Status, &f.Title); err != nil {
				_ = rows.Close()
				return err
			}
			have[[2]string{f.Check, f.Target}] = f
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}

		seen := map[[2]string]bool{}
		for _, f := range out.Findings {
			key := [2]string{f.Check, f.Target}
			if seen[key] {
				continue
			}
			seen[key] = true
			f.Family, f.Status = fam, statusOpen
			ev, err := json.Marshal(clipEvidence(f.Evidence))
			if err != nil {
				return err
			}
			old, existed := have[key]
			if !existed {
				if _, err := tx.ExecContext(ctx, `INSERT INTO security_findings
					(check_id, target, family, severity, status, title, evidence, first_seen, last_seen)
					VALUES (?, ?, ?, ?, 'open', ?, ?, ?, ?)`,
					f.Check, f.Target, fam, f.Severity, f.Title, string(ev), now, now); err != nil {
					return err
				}
				if err := addEvent(ctx, tx, f.Check, f.Target, now, "opened", f.Title); err != nil {
					return err
				}
				ch.opened = append(ch.opened, f)
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE security_findings SET severity = ?, status = 'open', title = ?, evidence = ?, last_seen = ?, resolved_at = '' WHERE id = ?`,
				f.Severity, f.Title, string(ev), now, old.ID); err != nil {
				return err
			}
			if old.Status == statusResolved {
				if err := addEvent(ctx, tx, f.Check, f.Target, now, "reopened", f.Title); err != nil {
					return err
				}
				ch.opened = append(ch.opened, f)
			}
		}
		for key, f := range have {
			if seen[key] || f.Status != statusOpen || (out.Keep != nil && out.Keep(f)) {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE security_findings SET status = 'resolved', resolved_at = ? WHERE id = ?`, now, f.ID); err != nil {
				return err
			}
			if err := addEvent(ctx, tx, f.Check, f.Target, now, "resolved", ""); err != nil {
				return err
			}
			ch.resolved = append(ch.resolved, f)
		}
		return nil
	})
	return ch, err
}

func addEvent(ctx context.Context, tx *sql.Tx, check, target, at, kind, detail string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO security_events (check_id, target, at, kind, detail) VALUES (?, ?, ?, ?, ?)`,
		check, target, at, kind, detail)
	return err
}

var notifySeverity = map[Severity]notify.Severity{
	Critical: notify.Critical, High: notify.Warning, Medium: notify.Warning, Low: notify.Info,
}

// announce sends one notification per transition. Info findings are advice, so
// they are not sent.
func (e *Engine) announce(ctx context.Context, ch changes) {
	event := func(f Finding, resolved bool) {
		sev, ok := notifySeverity[f.Severity]
		if !ok {
			return
		}
		subject := f.Title
		if resolved {
			subject = "Resolved: " + subject
		}
		e.notify.Emit(ctx, notify.Event{
			Kind: notify.KindSecurityFinding, Severity: sev,
			Key: notify.KindSecurityFinding + ":" + f.Check + ":" + f.Target, Subject: clipSubject(subject),
			Body: strings.Join(clipEvidence(f.Evidence), "\n"), Source: "security", Resolved: resolved, Link: "/security",
		})
	}
	changed := map[string]int{}
	for _, f := range ch.opened {
		event(f, false)
		if f.Check == "integrity.php_changed" || f.Check == "integrity.php_new" {
			site, _, _ := strings.Cut(f.Target, ":")
			changed[site]++
		}
	}
	for _, f := range ch.resolved {
		event(f, true)
	}
	for site, n := range changed {
		e.notify.Emit(ctx, notify.Event{
			Kind: notify.KindIntegrityChanged, Key: notify.KindIntegrityChanged + ":" + site,
			Subject: clipSubject(fmt.Sprintf("%d code file(s) of %s differ from the baseline", n, site)),
			Source:  "security", Link: "/security",
		})
	}
}

func clipSubject(s string) string {
	if len(s) > 200 {
		return strings.ToValidUTF8(s[:197], "") + "..."
	}
	return s
}

func (e *Engine) trim(ctx context.Context) error {
	before := stamp(e.now().Add(-retention))
	for _, q := range []string{
		`DELETE FROM security_runs WHERE started_at < ?`,
		`DELETE FROM security_events WHERE at < ?`,
		`DELETE FROM security_findings WHERE status = 'resolved' AND resolved_at < ?`,
	} {
		if _, err := e.st.DB().ExecContext(ctx, q, before); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) expireAccepts(ctx context.Context) error {
	now := stamp(e.now())
	return e.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO security_events (check_id, target, at, kind, detail)
			SELECT check_id, target, ?, 'unaccepted', 'the acceptance expired' FROM security_accepts
			WHERE expires_at != '' AND expires_at <= ?`, now, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM security_accepts WHERE expires_at != '' AND expires_at <= ?`, now)
		return err
	})
}

func (e *Engine) accepts(ctx context.Context) (map[[2]string]*Acceptance, error) {
	rows, err := e.st.DB().QueryContext(ctx, `SELECT check_id, target, reason, accepted_at, expires_at FROM security_accepts
		WHERE expires_at = '' OR expires_at > ?`, stamp(e.now()))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[[2]string]*Acceptance{}
	for rows.Next() {
		var check, target, reason, at, exp string
		if err := rows.Scan(&check, &target, &reason, &at, &exp); err != nil {
			return nil, err
		}
		out[[2]string{check, target}] = &Acceptance{Reason: reason, AcceptedAt: parseStamp(at), ExpiresAt: stampPtr(exp), Whole: target == "*"}
	}
	return out, rows.Err()
}

var severityRank = map[Severity]int{Critical: 0, High: 1, Medium: 2, Low: 3, Info: 4}

func (e *Engine) findings(ctx context.Context, where string, args ...any) ([]Finding, error) {
	accepted, err := e.accepts(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := e.st.DB().QueryContext(ctx, `SELECT id, check_id, target, family, severity, status, title, evidence, first_seen, last_seen, resolved_at
		FROM security_findings `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Finding{}
	for rows.Next() {
		var f Finding
		var ev, first, last, res string
		if err := rows.Scan(&f.ID, &f.Check, &f.Target, &f.Family, &f.Severity, &f.Status, &f.Title, &ev, &first, &last, &res); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(ev), &f.Evidence); err != nil {
			return nil, fmt.Errorf("security: evidence of finding %d: %w", f.ID, err)
		}
		if f.Evidence == nil {
			f.Evidence = []string{}
		}
		f.FirstSeen, f.LastSeen, f.ResolvedAt = parseStamp(first), parseStamp(last), stampPtr(res)
		info := catalogue[f.Check]
		f.Fix, f.Link = info.fix, info.link
		if a := accepted[[2]string{f.Check, f.Target}]; a != nil {
			f.Accepted = a
		} else {
			f.Accepted = accepted[[2]string{f.Check, "*"}]
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b Finding) int {
		if d := severityRank[a.Severity] - severityRank[b.Severity]; d != 0 {
			return d
		}
		return strings.Compare(a.Check+" "+a.Target, b.Check+" "+b.Target)
	})
	return out, nil
}

// Findings lists findings. status is "open", "resolved" or "" for both; resolved
// ones older than 30 days are left out.
func (e *Engine) Findings(ctx context.Context, status string, family Family) ([]Finding, error) {
	since := stamp(e.now().Add(-30 * 24 * time.Hour))
	return e.findings(ctx, `WHERE (?1 = '' OR status = ?1) AND (?2 = '' OR family = ?2) AND (status = 'open' OR resolved_at >= ?3)`,
		status, string(family), since)
}

// Finding returns one finding.
func (e *Engine) Finding(ctx context.Context, id int64) (Finding, error) {
	fs, err := e.findings(ctx, `WHERE id = ?`, id)
	if err != nil {
		return Finding{}, err
	}
	if len(fs) == 0 {
		return Finding{}, ErrNotFound
	}
	return fs[0], nil
}

// History is the events of one finding, newest first.
func (e *Engine) History(ctx context.Context, id int64) ([]Event, error) {
	f, err := e.Finding(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := e.st.DB().QueryContext(ctx, `SELECT at, kind, detail FROM security_events
		WHERE check_id = ? AND target IN (?, '*') ORDER BY at DESC, id DESC LIMIT 100`, f.Check, f.Target)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Event{}
	for rows.Next() {
		var ev Event
		var at string
		if err := rows.Scan(&at, &ev.Kind, &ev.Detail); err != nil {
			return nil, err
		}
		ev.At = parseStamp(at)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// Note records something done to a finding, such as a fix.
func (e *Engine) Note(ctx context.Context, check, target, kind, detail string) {
	err := e.st.WithTx(ctx, func(tx *sql.Tx) error {
		return addEvent(ctx, tx, check, target, stamp(e.now()), kind, detail)
	})
	if err != nil {
		e.logger.Warn("security: record a finding event", "check", check, "error", err)
	}
}

// resolve closes one finding a fix has just dealt with.
func (e *Engine) resolve(ctx context.Context, f Finding) error {
	now := stamp(e.now())
	err := e.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE security_findings SET status = 'resolved', resolved_at = ? WHERE id = ?`, now, f.ID); err != nil {
			return err
		}
		return addEvent(ctx, tx, f.Check, f.Target, now, "fixed", "")
	})
	if err == nil {
		e.announce(ctx, changes{resolved: []Finding{f}})
	}
	return err
}

// Runs lists the last 50 scans, newest first.
func (e *Engine) Runs(ctx context.Context) ([]Run, error) { return e.runs(ctx, 50) }

func (e *Engine) runs(ctx context.Context, limit int) ([]Run, error) {
	rows, err := e.st.DB().QueryContext(ctx, `SELECT id, trigger, families, started_at, finished_at, score, errors
		FROM security_runs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Run{}
	for rows.Next() {
		var r Run
		var fams, started, finished, errs string
		var score sql.NullInt64
		if err := rows.Scan(&r.ID, &r.Trigger, &fams, &started, &finished, &score, &errs); err != nil {
			return nil, err
		}
		for _, f := range strings.Split(fams, ",") {
			r.Families = append(r.Families, Family(f))
		}
		r.StartedAt, r.FinishedAt = parseStamp(started), stampPtr(finished)
		if score.Valid {
			n := int(score.Int64)
			r.Score = &n
		}
		r.Errors = map[Family]string{}
		if err := json.Unmarshal([]byte(errs), &r.Errors); err != nil {
			return nil, fmt.Errorf("security: errors of run %d: %w", r.ID, err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Overview is the score, the family cards and the open findings. It reads only
// what the last scans stored.
func (e *Engine) Overview(ctx context.Context) (Overview, error) {
	open, err := e.findings(ctx, `WHERE status = 'open'`)
	if err != nil {
		return Overview{}, err
	}
	runs, err := e.runs(ctx, 200)
	if err != nil {
		return Overview{}, err
	}
	ov := Overview{Findings: open, Scanning: e.Scanning()}
	for i := range runs {
		if runs[i].FinishedAt != nil {
			ov.LastRun = &runs[i]
			score := Score(open)
			ov.Score = &score
			break
		}
	}
	for _, fam := range Families {
		sum := FamilySummary{Family: fam, Counts: map[Severity]int{}}
		for _, r := range runs { // newest first
			if r.FinishedAt != nil && slices.Contains(r.Families, fam) {
				sum.ScannedAt, sum.Error = r.FinishedAt, r.Errors[fam]
				break
			}
		}
		for _, f := range open {
			if f.Family == fam && f.Accepted == nil {
				sum.Counts[f.Severity]++
			}
		}
		ov.Families = append(ov.Families, sum)
	}
	return ov, nil
}

// Accept records that the operator accepts a finding's risk. whole accepts every
// finding of the same check.
func (e *Engine) Accept(ctx context.Context, id int64, reason string, expires *time.Time, whole bool) error {
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > maxReason {
		return fmt.Errorf("%w: a reason of 1 to %d characters is required", ErrInvalid, maxReason)
	}
	exp := ""
	if expires != nil {
		if !expires.After(e.now()) {
			return fmt.Errorf("%w: the expiry must be in the future", ErrInvalid)
		}
		exp = stamp(*expires)
	}
	f, err := e.Finding(ctx, id)
	if err != nil {
		return err
	}
	target := f.Target
	if whole {
		target = "*"
	}
	now := stamp(e.now())
	return e.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO security_accepts (check_id, target, reason, accepted_at, expires_at)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT (check_id, target) DO UPDATE SET
			reason = excluded.reason, accepted_at = excluded.accepted_at, expires_at = excluded.expires_at`,
			f.Check, target, reason, now, exp); err != nil {
			return err
		}
		return addEvent(ctx, tx, f.Check, target, now, "accepted", reason)
	})
}

// Unaccept removes the acceptance that covers a finding.
func (e *Engine) Unaccept(ctx context.Context, id int64) error {
	f, err := e.Finding(ctx, id)
	if err != nil {
		return err
	}
	if f.Accepted == nil {
		return nil
	}
	target := f.Target
	if f.Accepted.Whole {
		target = "*"
	}
	return e.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM security_accepts WHERE check_id = ? AND target = ?`, f.Check, target); err != nil {
			return err
		}
		return addEvent(ctx, tx, f.Check, target, stamp(e.now()), "unaccepted", "")
	})
}

// setState and getState keep what a scan learned that is not a finding.
func setState(ctx context.Context, st *store.Store, name string, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = st.DB().ExecContext(ctx, `INSERT INTO security_state (name, value) VALUES (?, ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, name, string(body))
	return err
}

func getState(ctx context.Context, st *store.Store, name string, v any) error {
	var body string
	err := st.DB().QueryRowContext(ctx, `SELECT value FROM security_state WHERE name = ?`, name).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(body), v)
}
