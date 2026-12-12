package php

import (
	"bufio"
	"io"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// SlowLog is a pool's PHP-FPM slow log, in the site log folder so the existing
// log rotation and the PHP unit's ReadWritePaths already cover it (plan D7).
func (p Paths) SlowLog(pool string) string {
	return path.Join(p.SiteLogDir(), "php-slow-"+pool+".log")
}

// SlowEntry is one request that passed request_slowlog_timeout: when, which pool
// and worker, the script, and the stack at the moment of the dump.
type SlowEntry struct {
	At     string   `json:"at"`
	Pool   string   `json:"pool"`
	PID    int      `json:"pid"`
	Script string   `json:"script"`
	Frames []string `json:"frames"`
}

// slowHeader is "[12-Dec-2026 10:00:02]  [pool example] pid 4242".
var slowHeader = regexp.MustCompile(`^\[(.+?)\]\s+\[pool ([^\]]+)\] pid (\d+)$`)

// ParseSlowlog reads every entry in r. A block that does not match the format is
// skipped, not an error: the log is written by PHP-FPM and a half-written block
// at the end is normal while a request is still running.
func ParseSlowlog(r io.Reader) []SlowEntry {
	var out []SlowEntry
	var cur *SlowEntry
	flush := func() {
		if cur != nil && cur.Script != "" {
			out = append(out, *cur)
		}
		cur = nil
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			flush()
			continue
		}
		if m := slowHeader.FindStringSubmatch(line); m != nil {
			flush()
			pid, _ := strconv.Atoi(m[3])
			cur = &SlowEntry{At: m[1], Pool: m[2], PID: pid}
			continue
		}
		if cur == nil {
			continue
		}
		if v, ok := strings.CutPrefix(line, "script_filename = "); ok {
			cur.Script = v
			continue
		}
		if strings.HasPrefix(line, "[0x") {
			cur.Frames = append(cur.Frames, line)
		}
	}
	// A read error ends the scan early; what was parsed so far is still returned.
	_ = sc.Err()
	flush()
	return out
}

// ReadSlowlog returns the newest limit entries of a slow log, reading at most
// maxBytes from its end. A missing file is no entries.
func ReadSlowlog(file string, limit int, maxBytes int64) ([]SlowEntry, error) {
	f, err := os.Open(file)
	if err != nil {
		if os.IsNotExist(err) {
			return []SlowEntry{}, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	start := int64(0)
	if st.Size() > maxBytes {
		start = st.Size() - maxBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	r := bufio.NewReader(f)
	if start > 0 {
		// The first line is cut somewhere; drop it.
		if _, err := r.ReadString('\n'); err != nil && err != io.EOF {
			return nil, err
		}
	}
	entries := ParseSlowlog(r)
	if limit > 0 && len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	if entries == nil {
		entries = []SlowEntry{}
	}
	return entries, nil
}
