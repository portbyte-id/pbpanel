package sites

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/portbyte-id/server-panel/internal/confedit"
	"github.com/portbyte-id/server-panel/internal/nginx"
)

// Maintenance mode for one site (docs/design/maintenance-mode-plan.md). The
// switch lives in the site's own `pb:maint` block and two panel files; the rest
// of the site file is never re-rendered for it.

// MaintSettings is what the operator set for a site's maintenance.
type MaintSettings struct {
	Active    bool     `json:"active"`
	Page      string   `json:"page"`
	Allow     []string `json:"allow"`
	OpenPaths []string `json:"open_paths"`
	Token     string   `json:"token"`
	UpdatedAt string   `json:"updated_at"`
}

// MaintInput is a change to a site's maintenance. RotateToken makes a new bypass
// link while maintenance stays on. Turning maintenance on always makes one.
type MaintInput struct {
	Active      bool     `json:"active"`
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
	// Effective is "off", "on", or "overridden_by_disabled".
	Effective string `json:"effective"`
	// BypassQuery is the query that opens the real site, when a token exists.
	BypassQuery string `json:"bypass_query"`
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
	case !row.Active:
		st.Effective = "off"
	case s.Disabled:
		st.Effective = "overridden_by_disabled"
	default:
		st.Effective = "on"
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
		active                             int
		page, allow, paths, token, updated string
	)
	err := q.QueryRowContext(ctx,
		`SELECT active, page, allow, open_paths, token, updated_at FROM site_maint WHERE domain = ?`, domain,
	).Scan(&active, &page, &allow, &paths, &token, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return MaintSettings{Allow: []string{}, OpenPaths: []string{}}, false, nil
	}
	if err != nil {
		return MaintSettings{}, false, fmt.Errorf("sites: read maintenance of %s: %w", domain, err)
	}
	out := MaintSettings{Active: active == 1, Page: page, Token: token, UpdatedAt: updated}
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
	_, err = db.ExecContext(ctx, `INSERT INTO site_maint (domain, active, page, allow, open_paths, token, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(domain) DO UPDATE SET active = excluded.active, page = excluded.page, allow = excluded.allow,
open_paths = excluded.open_paths, token = excluded.token, updated_at = excluded.updated_at`,
		domain, active, s.Page, string(allow), string(paths), s.Token, s.UpdatedAt)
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
		Active: in.Active, Page: in.Page, Allow: allow, OpenPaths: paths,
		UpdatedAt: m.now().UTC().Format(time.RFC3339),
	}
	// A new window gets a new bypass link, so a link from an earlier window stops
	// working. The token is kept while the switch stays on.
	if in.Active {
		if !prev.Active || in.RotateToken || prev.Token == "" {
			if next.Token, err = newMaintToken(); err != nil {
				return MaintState{}, err
			}
		} else {
			next.Token = prev.Token
		}
	}

	content, err := m.fs.ReadFile(m.p.SiteFile(s.Domain))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return MaintState{}, fmt.Errorf("sites: read %s: %w", m.p.SiteFile(s.Domain), err)
	}
	if !nginx.HasBlock(content, nginx.BlockMaint) {
		switch {
		case hadRow:
			// The panel managed this site's maintenance before, so the block was
			// removed by hand. Writing it back silently would undo that choice.
			return MaintState{}, fmt.Errorf("%w: %s: the maintenance block is missing from the site file; put back the `%s` and `%s` lines, or regenerate the site file",
				ErrDetached, s.Domain, beginLine(nginx.BlockMaint), endLine(nginx.BlockMaint))
		case next.Active:
			inserted, ok := nginx.InsertBlock(content, nginx.BlockMaint)
			if !ok {
				return MaintState{}, invalid("site_file", "the site file has no `server {` line to attach maintenance to; add the two lines `%s` and `%s` inside the server block, or regenerate the site file", beginLine(nginx.BlockMaint), endLine(nginx.BlockMaint))
			}
			content = inserted
		}
	}

	rendered, err := m.p.RenderMaint(nginx.MaintConfig{
		Domain: s.Domain, Active: next.Active, Disabled: s.Disabled,
		Allow: next.Allow, OpenPaths: next.OpenPaths, Token: next.Token,
	}, []byte(next.Page))
	if err != nil {
		return MaintState{}, invalid("maintenance", "%s", err)
	}
	if nginx.HasBlock(content, nginx.BlockMaint) {
		replaced, ok := nginx.ReplaceBlock(content, nginx.BlockMaint, rendered.Block)
		if !ok {
			return MaintState{}, fmt.Errorf("sites: %s: the maintenance block vanished while rendering", s.Domain)
		}
		content = replaced
	}

	if err := m.putMaint(ctx, s.Domain, next, true); err != nil {
		return MaintState{}, fmt.Errorf("sites: store the maintenance of %s: %w", s.Domain, err)
	}
	restore := func(err error) error {
		if rbErr := m.putMaint(context.WithoutCancel(ctx), s.Domain, prev, hadRow); rbErr != nil {
			return errors.Join(err, fmt.Errorf("sites: restoring the maintenance of %s in the database: %w", s.Domain, rbErr))
		}
		return err
	}

	off := !next.Active || s.Disabled
	files := []confedit.File{
		{Path: m.p.SiteFile(s.Domain), Content: content},
		maintFile(m.p.MaintHTTPFile(s.Domain), rendered.HTTP, off),
		maintFile(m.p.MaintPage(s.Domain), rendered.Page, off),
	}
	// The panel-http.conf include of the maintenance directory is part of the
	// settings files; bring them up to date in the same apply, as the firewall does.
	settings, err := m.staleSettingsFiles(ctx)
	if err != nil {
		return MaintState{}, restore(err)
	}
	files = append(files, settings...)

	if _, err := m.ap.Apply(ctx, confedit.Change{
		Files: files, Services: []confedit.Service{m.svc}, Reason: "maintenance " + s.Domain,
	}); err != nil {
		return MaintState{}, restore(err)
	}
	return m.maintState(ctx, s)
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
	rendered, err := m.p.RenderMaint(nginx.MaintConfig{
		Domain: s.Domain, Active: prev.Active, Disabled: s.Disabled,
		Allow: prev.Allow, OpenPaths: prev.OpenPaths, Token: prev.Token,
	}, []byte(prev.Page))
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
