package sites

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"time"

	"github.com/portbyte-id/server-panel/internal/confedit"
	"github.com/portbyte-id/server-panel/internal/nginx"
)

// Maintenance mode for one site (docs/design/maintenance-mode-plan.md). The
// switch lives in the site's own `pb:maint` block and two panel files; the rest
// of the site file is never re-rendered for it.

// maintTimeLayout is how window times are stored and shown: RFC 3339 in UTC.
const maintTimeLayout = time.RFC3339

// MaintSettings is what the operator set for a site's maintenance.
type MaintSettings struct {
	Active bool `json:"active"`
	// StartsAt is a scheduled window's start, while it waits for the cron job.
	// Empty when the window is on now, or when maintenance is off.
	StartsAt string `json:"starts_at"`
	// EndsAt is when the window ends by itself. Empty means until switched off.
	EndsAt    string   `json:"ends_at"`
	Page      string   `json:"page"`
	Allow     []string `json:"allow"`
	OpenPaths []string `json:"open_paths"`
	Token     string   `json:"token"`
	UpdatedAt string   `json:"updated_at"`
}

// MaintInput is a change to a site's maintenance. StartsAt in the future makes a
// scheduled window; EndsAt ends the window by itself. RotateToken makes a new
// bypass link while maintenance stays on. Turning maintenance on always makes one.
type MaintInput struct {
	Active      bool     `json:"active"`
	StartsAt    string   `json:"starts_at"`
	EndsAt      string   `json:"ends_at"`
	Page        string   `json:"page"`
	Allow       []string `json:"allow"`
	OpenPaths   []string `json:"open_paths"`
	RotateToken bool     `json:"rotate_token"`
}

// MaintState is a site's maintenance as the UI shows it.
type MaintState struct {
	MaintSettings
	Domain string `json:"domain"`
	// Attached is whether the site file carries the maintenance block.
	Attached bool `json:"attached"`
	// Disabled is whether the site is switched off. A disabled site shows its
	// disabled page, not maintenance.
	Disabled bool `json:"disabled"`
	// Effective is "off", "scheduled", "on", or "overridden_by_disabled".
	Effective string `json:"effective"`
	// BypassQuery is the query that opens the real site, when a token exists.
	BypassQuery string `json:"bypass_query"`
}

// MaintSummary is the effective maintenance of every site that has a window on or
// waiting, keyed by domain: "on", "scheduled" or "overridden_by_disabled". A site
// not in the map is off. One query, for the sites list.
func (m *Manager) MaintSummary(ctx context.Context) (map[string]string, error) {
	rows, err := m.st.DB().QueryContext(ctx, `SELECT m.domain, m.active, COALESCE(m.starts_at, ''), s.disabled
		FROM site_maint m JOIN sites s ON s.domain = m.domain
		WHERE m.active = 1 OR COALESCE(m.starts_at, '') <> ''`)
	if err != nil {
		return nil, fmt.Errorf("sites: maintenance summary: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]string)
	for rows.Next() {
		var (
			domain, starts string
			active, dis    int
		)
		if err := rows.Scan(&domain, &active, &starts, &dis); err != nil {
			return nil, fmt.Errorf("sites: maintenance summary: %w", err)
		}
		switch {
		case active == 1 && dis == 1:
			out[domain] = "overridden_by_disabled"
		case active == 1:
			out[domain] = "on"
		default:
			out[domain] = "scheduled"
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sites: maintenance summary: %w", err)
	}
	return out, nil
}

// MaintTransition is one scheduled window the cron job switched on (Started) or
// off.
type MaintTransition struct {
	Domain  string `json:"domain"`
	Started bool   `json:"started"`
}

// Maint returns a site's maintenance state.
func (m *Manager) Maint(ctx context.Context, domain string) (MaintState, error) {
	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return MaintState{}, err
	}
	return m.maintState(ctx, s)
}

func (m *Manager) maintState(ctx context.Context, s Site) (MaintState, error) {
	row, _, err := m.maintRow(ctx, m.st.DB(), s.Domain)
	if err != nil {
		return MaintState{}, err
	}
	content, err := m.fs.ReadFile(m.p.SiteFile(s.Domain))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return MaintState{}, fmt.Errorf("sites: read %s: %w", m.p.SiteFile(s.Domain), err)
	}
	st := MaintState{
		MaintSettings: row, Domain: s.Domain, Disabled: s.Disabled,
		Attached: nginx.HasBlock(content, nginx.BlockMaint),
	}
	switch {
	case row.Active && s.Disabled:
		st.Effective = "overridden_by_disabled"
	case row.Active:
		st.Effective = "on"
	case row.StartsAt != "":
		st.Effective = "scheduled"
	default:
		st.Effective = "off"
	}
	if row.Token != "" {
		st.BypassQuery = "?pb_bypass=" + row.Token
	}
	return st, nil
}

// maintRow reads a site's stored maintenance settings. A site without a row has
// maintenance off.
func (m *Manager) maintRow(ctx context.Context, q queryer, domain string) (MaintSettings, bool, error) {
	var (
		active                                           int
		starts, ends, page, allow, paths, token, updated string
	)
	err := q.QueryRowContext(ctx,
		`SELECT active, COALESCE(starts_at, ''), COALESCE(ends_at, ''), page, allow, open_paths, token, updated_at
		 FROM site_maint WHERE domain = ?`, domain,
	).Scan(&active, &starts, &ends, &page, &allow, &paths, &token, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return MaintSettings{Allow: []string{}, OpenPaths: []string{}}, false, nil
	}
	if err != nil {
		return MaintSettings{}, false, fmt.Errorf("sites: read maintenance of %s: %w", domain, err)
	}
	out := MaintSettings{Active: active == 1, StartsAt: starts, EndsAt: ends, Page: page, Token: token, UpdatedAt: updated}
	if err := json.Unmarshal([]byte(allow), &out.Allow); err != nil {
		return MaintSettings{}, false, fmt.Errorf("sites: maintenance allow-list of %s: %w", domain, err)
	}
	if err := json.Unmarshal([]byte(paths), &out.OpenPaths); err != nil {
		return MaintSettings{}, false, fmt.Errorf("sites: maintenance open paths of %s: %w", domain, err)
	}
	if out.Allow == nil {
		out.Allow = []string{}
	}
	if out.OpenPaths == nil {
		out.OpenPaths = []string{}
	}
	return out, true, nil
}

// putMaint stores a site's maintenance settings. With hadRow false it removes the
// row instead, which is how a rollback undoes the first change for a site.
func (m *Manager) putMaint(ctx context.Context, domain string, s MaintSettings, hadRow bool) error {
	db := m.st.DB()
	if !hadRow {
		_, err := db.ExecContext(ctx, `DELETE FROM site_maint WHERE domain = ?`, domain)
		return err
	}
	allow, err := json.Marshal(s.Allow)
	if err != nil {
		return err
	}
	paths, err := json.Marshal(s.OpenPaths)
	if err != nil {
		return err
	}
	active := 0
	if s.Active {
		active = 1
	}
	_, err = db.ExecContext(ctx, `INSERT INTO site_maint (domain, active, starts_at, ends_at, page, allow, open_paths, token, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(domain) DO UPDATE SET active = excluded.active, starts_at = excluded.starts_at, ends_at = excluded.ends_at,
page = excluded.page, allow = excluded.allow, open_paths = excluded.open_paths, token = excluded.token, updated_at = excluded.updated_at`,
		domain, active, s.StartsAt, s.EndsAt, s.Page, string(allow), string(paths), s.Token, s.UpdatedAt)
	return err
}

// newMaintToken draws a bypass token from the system's random source.
func newMaintToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("sites: maintenance token: %w", err)
	}
	return nginx.NewMaintToken(b)
}

// parseMaintTime reads a window time. Empty means none; the result is in UTC.
func parseMaintTime(field, raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, invalid(field, "use a date and time such as 2026-12-13T02:00:00Z")
	}
	return t.UTC(), nil
}

// maintWindow checks the schedule of a change and returns the times to store.
// With maintenance off there is no schedule. A start in the future makes the
// window wait; a start in the past, or none, makes it on now.
func maintWindow(in MaintInput, now time.Time) (starts, ends string, pending bool, err error) {
	if !in.Active {
		return "", "", false, nil
	}
	start, err := parseMaintTime("starts_at", in.StartsAt)
	if err != nil {
		return "", "", false, err
	}
	end, err := parseMaintTime("ends_at", in.EndsAt)
	if err != nil {
		return "", "", false, err
	}
	pending = !start.IsZero() && start.After(now)
	if !end.IsZero() {
		if !end.After(now) {
			return "", "", false, invalid("ends_at", "must be later than now")
		}
		if pending && !end.After(start) {
			return "", "", false, invalid("ends_at", "must be later than starts_at")
		}
		ends = end.Format(maintTimeLayout)
	}
	if pending {
		starts = start.Format(maintTimeLayout)
	}
	return starts, ends, pending, nil
}

// maintRetry is the Retry-After in seconds for a window: the time left until it
// ends, at least a minute. Zero (the nginx default) when the window has no end.
func maintRetry(endsAt string, now time.Time) int {
	end, err := time.Parse(time.RFC3339, endsAt)
	if endsAt == "" || err != nil {
		return 0
	}
	return max(int(math.Ceil(end.Sub(now).Seconds())), 60)
}

// SetMaint changes a site's maintenance. The settings are stored, the site's
// `pb:maint` block and the two panel files are rendered, and everything goes
// through confedit like the other changes: `nginx -t` runs before the reload, and
// a rejection puts the files and the stored settings back.
func (m *Manager) SetMaint(ctx context.Context, domain string, in MaintInput) (MaintState, error) {
	allow, err := nginx.CheckMaintAllow(in.Allow)
	if err != nil {
		return MaintState{}, invalid("allow", "%s", err)
	}
	paths, err := nginx.CheckMaintOpenPaths(in.OpenPaths)
	if err != nil {
		return MaintState{}, invalid("open_paths", "%s", err)
	}
	if err := nginx.CheckMaintPage(in.Page); err != nil {
		return MaintState{}, invalid("page", "%s", err)
	}
	if in.RotateToken && !in.Active {
		return MaintState{}, invalid("rotate_token", "turn maintenance on to get a new bypass link")
	}
	starts, ends, pending, err := maintWindow(in, m.now())
	if err != nil {
		return MaintState{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return MaintState{}, err
	}
	prev, hadRow, err := m.maintRow(ctx, m.st.DB(), s.Domain)
	if err != nil {
		return MaintState{}, err
	}

	next := MaintSettings{
		Active: in.Active && !pending, StartsAt: starts, EndsAt: ends,
		Page: in.Page, Allow: allow, OpenPaths: paths,
		UpdatedAt: m.now().UTC().Format(maintTimeLayout),
	}
	// A new window gets a new bypass link, so a link from an earlier window stops
	// working. The token is kept while the window stays on or waits.
	if next.Active || next.StartsAt != "" {
		if prev.Token == "" || in.RotateToken || (!prev.Active && prev.StartsAt == "") {
			if next.Token, err = newMaintToken(); err != nil {
				return MaintState{}, err
			}
		} else {
			next.Token = prev.Token
		}
	}
	return m.applyMaintLocked(ctx, s, prev, hadRow, next)
}

// ApplyDueMaint switches on the scheduled windows whose start has come and off
// the windows whose end has come. Each site is applied on its own, so one failure
// does not hold back the others; the failures are joined. now is the cron job's
// clock.
func (m *Manager) ApplyDueMaint(ctx context.Context, now time.Time) ([]MaintTransition, error) {
	rows, err := m.st.DB().QueryContext(ctx,
		`SELECT domain FROM site_maint WHERE COALESCE(starts_at, '') <> '' OR COALESCE(ends_at, '') <> ''`)
	if err != nil {
		return nil, fmt.Errorf("sites: list scheduled maintenance: %w", err)
	}
	var domains []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("sites: list scheduled maintenance: %w", err)
		}
		domains = append(domains, d)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("sites: list scheduled maintenance: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("sites: list scheduled maintenance: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	var (
		out  []MaintTransition
		errs []error
	)
	for _, d := range domains {
		prev, hadRow, err := m.maintRow(ctx, m.st.DB(), d)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		next, tr, due := maintDue(prev, now.UTC())
		if !due {
			continue
		}
		s, err := m.get(ctx, m.st.DB(), d)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		next.UpdatedAt = m.now().UTC().Format(maintTimeLayout)
		if _, err := m.applyMaintLocked(ctx, s, prev, hadRow, next); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", d, err))
			continue
		}
		tr.Domain = d
		out = append(out, tr)
	}
	return out, errors.Join(errs...)
}

// maintDue returns the settings a window moves to at now, and the transition, when
// its start or its end has come. A window that starts keeps its bypass link; one
// that ends is cleared, so the next window starts fresh.
func maintDue(prev MaintSettings, now time.Time) (MaintSettings, MaintTransition, bool) {
	if !prev.Active && prev.StartsAt != "" {
		if start, err := time.Parse(time.RFC3339, prev.StartsAt); err == nil && !start.After(now) {
			next := prev
			next.Active, next.StartsAt = true, ""
			return next, MaintTransition{Started: true}, true
		}
	}
	if prev.Active && prev.EndsAt != "" {
		if end, err := time.Parse(time.RFC3339, prev.EndsAt); err == nil && !end.After(now) {
			next := prev
			next.Active, next.StartsAt, next.EndsAt, next.Token = false, "", "", ""
			return next, MaintTransition{Started: false}, true
		}
	}
	return prev, MaintTransition{}, false
}

// maintChange is one site's maintenance change: the row before it, and the row it
// writes.
type maintChange struct {
	domain string
	prev   MaintSettings
	hadRow bool
	next   MaintSettings
}

// applyMaintLocked writes next as one site's maintenance. The caller holds m.mu.
func (m *Manager) applyMaintLocked(ctx context.Context, s Site, prev MaintSettings, hadRow bool, next MaintSettings) (MaintState, error) {
	files, err := m.planMaint(ctx, s, prev, hadRow, next)
	if err != nil {
		return MaintState{}, err
	}
	if err := m.commitMaint(ctx, []maintChange{{domain: s.Domain, prev: prev, hadRow: hadRow, next: next}},
		files, "maintenance "+s.Domain); err != nil {
		return MaintState{}, err
	}
	return m.maintState(ctx, s)
}

// planMaint renders the files of one site's maintenance: the site file with its
// `pb:maint` block (inserted into an old file that wants one), and the two panel
// files. It writes nothing; commitMaint stores and applies them.
func (m *Manager) planMaint(ctx context.Context, s Site, prev MaintSettings, hadRow bool, next MaintSettings) ([]confedit.File, error) {
	content, err := m.fs.ReadFile(m.p.SiteFile(s.Domain))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("sites: read %s: %w", m.p.SiteFile(s.Domain), err)
	}
	wantBlock := next.Active || next.StartsAt != ""
	if !nginx.HasBlock(content, nginx.BlockMaint) {
		switch {
		case hadRow:
			// The panel managed this site's maintenance before, so the block was
			// removed by hand. Writing it back silently would undo that choice.
			return nil, fmt.Errorf("%w: %s: the maintenance block is missing from the site file; put back the `%s` and `%s` lines, or regenerate the site file",
				ErrDetached, s.Domain, beginLine(nginx.BlockMaint), endLine(nginx.BlockMaint))
		case wantBlock:
			inserted, ok := nginx.InsertBlock(content, nginx.BlockMaint)
			if !ok {
				return nil, invalid("site_file", "the site file has no `server {` line to attach maintenance to; add the two lines `%s` and `%s` inside the server block, or regenerate the site file", beginLine(nginx.BlockMaint), endLine(nginx.BlockMaint))
			}
			content = inserted
		}
	}

	rendered, err := m.p.RenderMaint(m.maintConfig(s, next), []byte(next.Page))
	if err != nil {
		return nil, invalid("maintenance", "%s", err)
	}
	if nginx.HasBlock(content, nginx.BlockMaint) {
		replaced, ok := nginx.ReplaceBlock(content, nginx.BlockMaint, rendered.Block)
		if !ok {
			return nil, fmt.Errorf("sites: %s: the maintenance block vanished while rendering", s.Domain)
		}
		content = replaced
	}

	off := !next.Active || s.Disabled
	return []confedit.File{
		{Path: m.p.SiteFile(s.Domain), Content: content},
		maintFile(m.p.MaintHTTPFile(s.Domain), rendered.HTTP, off),
		maintFile(m.p.MaintPage(s.Domain), rendered.Page, off),
	}, nil
}

// commitMaint stores the changed rows and applies their files, with the settings
// files that are out of date, in one confedit apply: nginx -t runs before the
// reload. A failure puts every stored row back as it was.
func (m *Manager) commitMaint(ctx context.Context, changes []maintChange, files []confedit.File, reason string) error {
	restore := func(err error) error {
		var errs []error
		for i := len(changes) - 1; i >= 0; i-- {
			c := changes[i]
			if rbErr := m.putMaint(context.WithoutCancel(ctx), c.domain, c.prev, c.hadRow); rbErr != nil {
				errs = append(errs, fmt.Errorf("sites: restoring the maintenance of %s in the database: %w", c.domain, rbErr))
			}
		}
		if len(errs) == 0 {
			return err
		}
		return errors.Join(append([]error{err}, errs...)...)
	}
	for _, c := range changes {
		if err := m.putMaint(ctx, c.domain, c.next, true); err != nil {
			return restore(fmt.Errorf("sites: store the maintenance of %s: %w", c.domain, err))
		}
	}
	// The panel-http.conf include of the maintenance directory is part of the
	// settings files; bring them up to date in the same apply, as the firewall does.
	settings, err := m.staleSettingsFiles(ctx)
	if err != nil {
		return restore(err)
	}
	if _, err := m.ap.Apply(ctx, confedit.Change{
		Files: append(files, settings...), Services: []confedit.Service{m.svc}, Reason: reason,
	}); err != nil {
		return restore(err)
	}
	return nil
}

// maxMaintBulk caps one bulk change, so one apply stays a reasonable size.
const maxMaintBulk = 200

// SetMaintMany turns maintenance on or off for many sites in one change: one
// nginx test and one reload for all of them (plan D9). Every site is planned first.
// A site that cannot take the change (unknown, or with its block removed by hand)
// stops the whole change, and nothing is written. Turning on keeps each site's
// allow-list, open paths and page, and gives each a new bypass link. Turning off
// keeps those settings too, and clears any schedule.
func (m *Manager) SetMaintMany(ctx context.Context, domains []string, on bool) ([]MaintState, error) {
	seen := make(map[string]bool, len(domains))
	var names []string
	for _, d := range domains {
		if d != "" && !seen[d] {
			seen[d] = true
			names = append(names, d)
		}
	}
	if len(names) == 0 {
		return nil, invalid("domains", "name at least one site")
	}
	if len(names) > maxMaintBulk {
		return nil, invalid("domains", "at most %d sites at a time", maxMaintBulk)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now().UTC().Format(maintTimeLayout)
	var (
		sites   []Site
		changes []maintChange
		files   []confedit.File
		errs    []error
	)
	for _, d := range names {
		s, err := m.get(ctx, m.st.DB(), d)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		prev, hadRow, err := m.maintRow(ctx, m.st.DB(), s.Domain)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		next := MaintSettings{Active: on, Page: prev.Page, Allow: prev.Allow, OpenPaths: prev.OpenPaths, UpdatedAt: now}
		if on {
			if prev.Token == "" || !prev.Active {
				next.Token, err = newMaintToken()
			} else {
				next.Token = prev.Token
			}
			if err != nil {
				return nil, err
			}
		}
		siteFiles, err := m.planMaint(ctx, s, prev, hadRow, next)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		sites = append(sites, s)
		changes = append(changes, maintChange{domain: s.Domain, prev: prev, hadRow: hadRow, next: next})
		files = append(files, siteFiles...)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	if err := m.commitMaint(ctx, changes, files, fmt.Sprintf("maintenance %d sites (on=%t)", len(changes), on)); err != nil {
		return nil, err
	}
	out := make([]MaintState, 0, len(sites))
	for _, s := range sites {
		st, err := m.maintState(ctx, s)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// maintConfig is the renderer's input for a site and its settings at this moment.
func (m *Manager) maintConfig(s Site, st MaintSettings) nginx.MaintConfig {
	return nginx.MaintConfig{
		Domain: s.Domain, Active: st.Active, Disabled: s.Disabled,
		Allow: st.Allow, OpenPaths: st.OpenPaths, Token: st.Token,
		RetryAfter: maintRetry(st.EndsAt, m.now()),
	}
}

// maintFile is a panel file for maintenance: written with content, or removed
// when it should not exist.
func maintFile(p string, content []byte, remove bool) confedit.File {
	if remove {
		return confedit.File{Path: p, Delete: true}
	}
	return confedit.File{Path: p, Content: content}
}

// beginLine and endLine are the marker lines of a block, for messages.
func beginLine(name string) string { b, _ := nginx.BlockMarkers(name); return b }
func endLine(name string) string   { _, e := nginx.BlockMarkers(name); return e }

// maintRebuild re-renders the maintenance block of a site file from its stored
// settings. The whole-file render and the boot reconcile call it, so a rebuild
// keeps an active window instead of blanking it. It returns the content and the
// panel files that go with it; with no stored window it changes nothing.
func (m *Manager) maintRebuild(ctx context.Context, s Site, content []byte) ([]byte, []confedit.File, error) {
	prev, hadRow, err := m.maintRow(ctx, m.st.DB(), s.Domain)
	if err != nil {
		return content, nil, err
	}
	if !hadRow || !nginx.HasBlock(content, nginx.BlockMaint) {
		return content, nil, nil
	}
	rendered, err := m.p.RenderMaint(m.maintConfig(s, prev), []byte(prev.Page))
	if err != nil {
		return content, nil, err
	}
	next, ok := nginx.ReplaceBlock(content, nginx.BlockMaint, rendered.Block)
	if !ok {
		return content, nil, nil
	}
	off := !prev.Active || s.Disabled
	return next, []confedit.File{
		maintFile(m.p.MaintHTTPFile(s.Domain), rendered.HTTP, off),
		maintFile(m.p.MaintPage(s.Domain), rendered.Page, off),
	}, nil
}
