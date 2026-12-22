package sshauth

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

const journalTime = "2006-01-02 15:04:05 UTC"

// Follower reads the sshd journal forward, returning each attempt once.
type Follower struct {
	Journal Journalctl
	Units   []string // defaults to DefaultUnits
	Now     func() time.Time

	cursor string
	since  time.Time
}

// Reset forgets the position, so the next Poll starts from its lookback again.
func (f *Follower) Reset() { f.cursor, f.since = "", time.Time{} }

// Poll returns the attempts logged since the last call, oldest first. The first
// call reads lookback into the past.
func (f *Follower) Poll(ctx context.Context, lookback time.Duration) ([]Attempt, error) {
	now := time.Now
	if f.Now != nil {
		now = f.Now
	}
	if f.since.IsZero() {
		f.since = now().Add(-lookback)
	}
	// journalctl refuses a cursor together with --since, so it is one or the other.
	from := []string{"--since", f.since.UTC().Format(journalTime)}
	if f.cursor != "" {
		from = []string{"--after-cursor", f.cursor}
	}
	raw, err := f.Journal.query(ctx, f.Units, from...)
	if err != nil {
		if f.cursor != "" { // the journal was rotated away from under the cursor
			f.cursor, f.since = "", now()
		}
		return nil, err
	}
	var out []Attempt
	for _, line := range splitRecords(raw) {
		var r struct {
			Cursor string `json:"__CURSOR"`
		}
		if json.Unmarshal(line, &r) == nil && r.Cursor != "" {
			f.cursor = r.Cursor
		}
		if a, ok := parseRecord(line); ok {
			out = append(out, a)
		}
	}
	return out, nil
}

// Accepted returns the addresses with a successful login within span.
func (j Journalctl) Accepted(ctx context.Context, units []string, span time.Duration) ([]string, error) {
	raw, err := j.query(ctx, units,
		"--since", time.Now().Add(-span).UTC().Format(journalTime),
		"--grep", "Accepted ", "-n", itoa(MaxScan))
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, line := range splitRecords(raw) {
		if a, ok := parseRecord(line); ok && a.Outcome == OutcomeSuccess && !seen[a.IP] {
			seen[a.IP] = true
			out = append(out, a.IP)
		}
	}
	return out, nil
}

// query runs journalctl over the units. A --grep that matches nothing exits 1 with
// no output, which is an empty answer and not a failure.
func (j Journalctl) query(ctx context.Context, units []string, extra ...string) ([]byte, error) {
	if len(units) == 0 {
		units = DefaultUnits
	}
	args := append([]string{"--no-pager", "-o", "json", "-q"}, extra...)
	for _, u := range units {
		if !unitPattern.MatchString(u) {
			return nil, fmt.Errorf("%w: %q is not a unit name", ErrUnavailable, u)
		}
		args = append(args, "-u", u)
	}
	out, err := j.Run.Run(ctx, "journalctl", args...)
	if err != nil {
		if slices.Contains(extra, "--grep") && strings.TrimSpace(string(out)) == "" {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: journalctl: %v: %s", ErrUnavailable, err, strings.TrimSpace(string(out)))
	}
	return out, nil
}
