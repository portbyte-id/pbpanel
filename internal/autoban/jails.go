package autoban

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Errors the API maps to responses.
var (
	ErrNotFound      = errors.New("autoban: no such entry")
	ErrAlreadyBanned = errors.New("autoban: that address is already banned")
	ErrNotActive     = errors.New("autoban: that ban is no longer active")
	ErrNoAbuseKey    = errors.New("autoban: no AbuseIPDB API key is set")
	ErrNotReportable = errors.New("autoban: only public addresses are reported")
)

// FieldError is a request value that was refused, named after its JSON field.
type FieldError struct {
	Field, Msg string
	// Refused marks a well-formed value the never-ban list turned down.
	Refused bool
}

func (f *FieldError) Error() string { return "autoban: " + f.Field + ": " + f.Msg }

func fieldErr(field, format string, a ...any) error {
	return &FieldError{Field: field, Msg: fmt.Sprintf(format, a...)}
}

// Jail is one source of events and its ban policy.
type Jail struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// Threshold events within WindowSeconds ban. For abuseipdb it is the
	// confidence score that bans.
	Threshold     int     `json:"threshold"`
	WindowSeconds int     `json:"windowSeconds"`
	BanSeconds    int     `json:"banSeconds"`
	Factor        float64 `json:"factor"`
	MaxBanSeconds int     `json:"maxBanSeconds"`
	// PermanentAfter makes the ban after this many permanent. Zero never does.
	PermanentAfter int `json:"permanentAfter"`
	// Statuses are the response codes the http_4xx jail counts.
	Statuses []int `json:"statuses,omitempty"`
	// Paths are the path prefixes the scanner jail counts.
	Paths []string `json:"paths,omitempty"`
}

type jailOptions struct {
	Statuses []int    `json:"statuses,omitempty"`
	Paths    []string `json:"paths,omitempty"`
}

const jailColumns = `name, enabled, threshold, window_s, ban_s, factor, max_ban_s, permanent_after, options`

// Jails lists the jails in the order the page shows them.
func (e *Engine) Jails(ctx context.Context) ([]Jail, error) {
	rows, err := e.o.Store.DB().QueryContext(ctx, `SELECT `+jailColumns+` FROM fw_jails ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Jail{}
	for rows.Next() {
		var j Jail
		var enabled int
		var options string
		if err := rows.Scan(&j.Name, &enabled, &j.Threshold, &j.WindowSeconds, &j.BanSeconds,
			&j.Factor, &j.MaxBanSeconds, &j.PermanentAfter, &options); err != nil {
			return nil, err
		}
		var o jailOptions
		if err := json.Unmarshal([]byte(options), &o); err != nil {
			return nil, fmt.Errorf("autoban: jail %s options: %w", j.Name, err)
		}
		j.Enabled, j.Statuses, j.Paths = enabled == 1, o.Statuses, o.Paths
		out = append(out, j)
	}
	return out, rows.Err()
}

func (j Jail) validate() error {
	between := func(field string, v, lo, hi int) error {
		if v < lo || v > hi {
			return fieldErr(field, "must be between %d and %d", lo, hi)
		}
		return nil
	}
	threshold := between("threshold", j.Threshold, 1, 10000)
	if j.Name == JailAbuseIPDB {
		threshold = between("threshold", j.Threshold, 1, 100)
	}
	err := errors.Join(threshold,
		between("windowSeconds", j.WindowSeconds, 10, 86400),
		between("banSeconds", j.BanSeconds, 60, 31536000),
		between("permanentAfter", j.PermanentAfter, 0, 1000))
	switch {
	case err != nil:
		return err
	case !(j.Factor >= 1 && j.Factor <= 10):
		return fieldErr("factor", "must be between 1 and 10")
	case j.MaxBanSeconds < j.BanSeconds || j.MaxBanSeconds > 31536000:
		return fieldErr("maxBanSeconds", "must be at least the ban time and at most a year")
	}
	if j.Name == JailHTTP4xx {
		if len(j.Statuses) == 0 || len(j.Statuses) > 30 {
			return fieldErr("statuses", "list 1 to 30 status codes")
		}
		for _, s := range j.Statuses {
			if s < 400 || s > 499 {
				return fieldErr("statuses", "%d is not a 4xx status", s)
			}
		}
	}
	if j.Name == JailScanner {
		if len(j.Paths) == 0 || len(j.Paths) > 100 {
			return fieldErr("paths", "list 1 to 100 path prefixes")
		}
		for _, p := range j.Paths {
			if !strings.HasPrefix(p, "/") || len(p) < 2 || len(p) > 200 {
				return fieldErr("paths", "%q must start with / and be 2 to 200 characters", p)
			}
		}
	}
	return nil
}

// SetJail replaces one jail's configuration. The name must be an existing jail.
func (e *Engine) SetJail(ctx context.Context, j Jail) (Jail, error) {
	var exists int
	err := e.o.Store.DB().QueryRowContext(ctx, `SELECT 1 FROM fw_jails WHERE name = ?`, j.Name).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrNotFound
	}
	if err != nil {
		return j, err
	}
	if j.Name != JailHTTP4xx {
		j.Statuses = nil
	}
	if j.Name != JailScanner {
		j.Paths = nil
	}
	if err := j.validate(); err != nil {
		return j, err
	}
	options, err := json.Marshal(jailOptions{j.Statuses, j.Paths})
	if err != nil {
		return j, err
	}
	enabled := 0
	if j.Enabled {
		enabled = 1
	}
	if _, err := e.o.Store.DB().ExecContext(ctx,
		`UPDATE fw_jails SET enabled=?, threshold=?, window_s=?, ban_s=?, factor=?, max_ban_s=?, permanent_after=?, options=? WHERE name=?`,
		enabled, j.Threshold, j.WindowSeconds, j.BanSeconds, j.Factor, j.MaxBanSeconds, j.PermanentAfter, string(options), j.Name); err != nil {
		return j, err
	}
	e.invalidate()
	return j, nil
}
