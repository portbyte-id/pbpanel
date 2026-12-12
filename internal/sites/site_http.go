package sites

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/portbyte-id/server-panel/internal/cache"
	"github.com/portbyte-id/server-panel/internal/confedit"
	"github.com/portbyte-id/server-panel/internal/nginx"
)

// SiteHTTPResult is what SetRedirects and SetHeaders did.
type SiteHTTPResult struct {
	Redirects []nginx.Redirect   `json:"redirects"`
	Headers   nginx.HeaderConfig `json:"headers"`
	Apply     confedit.Result    `json:"-"`
}

// Redirects returns a site's redirect rules, in the order nginx tries them.
func (m *Manager) Redirects(ctx context.Context, domain string) ([]nginx.Redirect, error) {
	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return nil, err
	}
	rules, _, err := loadSiteHTTP(ctx, m.st.DB(), s.Domain)
	return rules, err
}

// Headers returns a site's response headers and alias redirect.
func (m *Manager) Headers(ctx context.Context, domain string) (nginx.HeaderConfig, error) {
	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return nginx.HeaderConfig{}, err
	}
	_, h, err := loadSiteHTTP(ctx, m.st.DB(), s.Domain)
	return h, err
}

// SetRedirects replaces a site's redirect rules. The rules are validated first,
// then the rules and the site file's redirects block and map file are written
// through confedit: `nginx -t` runs on the result before nginx reloads, and a
// rejection puts the files and the stored rules back.
func (m *Manager) SetRedirects(ctx context.Context, domain string, in []nginx.Redirect) (SiteHTTPResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return SiteHTTPResult{}, err
	}
	rules, err := nginx.CheckRedirects(in)
	if err != nil {
		return SiteHTTPResult{}, checkInvalid(err)
	}
	_, h, err := loadSiteHTTP(ctx, m.st.DB(), s.Domain)
	if err != nil {
		return SiteHTTPResult{}, err
	}
	return m.applySiteHTTP(ctx, s, rules, h, "redirects "+s.Domain)
}

// SetHeaders replaces a site's response headers and alias redirect, under the
// same apply and rollback as SetRedirects.
func (m *Manager) SetHeaders(ctx context.Context, domain string, in nginx.HeaderConfig) (SiteHTTPResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return SiteHTTPResult{}, err
	}
	rules, _, err := loadSiteHTTP(ctx, m.st.DB(), s.Domain)
	if err != nil {
		return SiteHTTPResult{}, err
	}
	return m.applySiteHTTP(ctx, s, rules, in, "headers "+s.Domain)
}

// applySiteHTTP validates the new state, renders it, stores it, and applies it.
// Everything that can fail on bad input fails before anything is written.
func (m *Manager) applySiteHTTP(ctx context.Context, s Site, rules []nginx.Redirect, h nginx.HeaderConfig, reason string) (SiteHTTPResult, error) {
	prevRules, prevH, err := loadSiteHTTP(ctx, m.st.DB(), s.Domain)
	if err != nil {
		return SiteHTTPResult{}, err
	}
	hasCert, err := m.hasCert(ctx, s.Domain)
	if err != nil {
		return SiteHTTPResult{}, err
	}
	h, err = nginx.CheckHeaders(h, hasCert)
	if err != nil {
		return SiteHTTPResult{}, checkInvalid(err)
	}
	cr, err := m.renderCache(ctx, s)
	if err != nil {
		return SiteHTTPResult{}, err
	}
	docs, err := renderSiteHTTP(m.p, s.Domain, rules, h, hasCert, cr)
	if err != nil {
		return SiteHTTPResult{}, checkInvalid(err)
	}
	files, err := m.siteHTTPFiles(ctx, s, docs)
	if err != nil {
		return SiteHTTPResult{}, err
	}
	if err := m.st.WithTx(ctx, func(tx *sql.Tx) error {
		return storeSiteHTTP(ctx, tx, s.Domain, rules, h)
	}); err != nil {
		return SiteHTTPResult{}, fmt.Errorf("sites: store the redirects and headers of %s: %w", s.Domain, err)
	}
	restore := func(err error) error {
		rbErr := m.st.WithTx(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
			return storeSiteHTTP(context.WithoutCancel(ctx), tx, s.Domain, prevRules, prevH)
		})
		if rbErr != nil {
			return errors.Join(err, fmt.Errorf("sites: restoring the redirects and headers of %s in the database: %w", s.Domain, rbErr))
		}
		return err
	}
	res, err := m.ap.Apply(ctx, confedit.Change{Files: files, Services: []confedit.Service{m.svc}, Reason: reason})
	if err != nil {
		return SiteHTTPResult{}, restore(err)
	}
	return SiteHTTPResult{Redirects: rules, Headers: h, Apply: res}, nil
}

// siteHTTPFiles is everything one redirect and header change writes: the site
// file with its two blocks (each inserted when the site file predates it and the
// block has something to say), the site's http file, and the panel's settings
// files when they are stale (panel-http.conf carries the include glob for the
// http files).
func (m *Manager) siteHTTPFiles(ctx context.Context, s Site, docs siteHTTPDocs) ([]confedit.File, error) {
	patch, err := m.newPatch(s)
	if err != nil {
		return nil, err
	}
	if err := patch.putBlock(nginx.BlockRedirects, docs.RedirectsBlock, docs.redirectsWanted()); err != nil {
		return nil, err
	}
	if err := patch.putBlock(nginx.BlockHeaders, docs.HeadersBlock, !docs.Headers.Empty()); err != nil {
		return nil, err
	}
	files := patch.files()
	files = append(files, confedit.File{Path: m.p.SiteHTTPFile(s.Domain), Content: docs.File})
	stale, err := m.staleSettingsFiles(ctx)
	if err != nil {
		return nil, err
	}
	return append(files, stale...), nil
}

// putBlock writes body into the named block of the site file. A file without the
// block gets it inserted, after the blocks that come before it, when insert is
// true; a file without it and with insert false is left alone, since an empty
// block needs nothing. It refuses a file with no server line to attach to.
func (p *sitePatch) putBlock(name string, body []byte, insert bool) error {
	if !nginx.HasBlock(p.content, name) {
		if !insert {
			return nil
		}
		next, ok := nginx.InsertBlock(p.content, name)
		if !ok {
			begin, end := nginx.BlockMarkers(name)
			return invalid("site_file", "the site file has no `server {` line to attach the %s rules to; add the two lines `%s` and `%s` inside the server block, or regenerate the site file", name, begin, end)
		}
		p.content, p.changed = next, true
	}
	next, found := nginx.ReplaceBlock(p.content, name, body)
	if !found {
		return fmt.Errorf("sites: the %s block of %s vanished while it was written", name, p.s.Domain)
	}
	if string(next) != string(p.content) {
		p.content, p.changed = next, true
	}
	return nil
}

// siteHTTPDocs is one site's rendered redirect and header parts.
type siteHTTPDocs struct {
	Rules          []nginx.Redirect
	Headers        nginx.HeaderConfig
	RedirectsBlock []byte
	HeadersBlock   []byte
	// Cache is the page cache's two parts: File carries its http half, and its
	// server half is the body of the pb:cache block.
	Cache cache.Rendered
	File  []byte
}

// redirectsWanted reports whether the redirects block has anything to say: a rule,
// or an alias redirect.
func (d siteHTTPDocs) redirectsWanted() bool {
	return len(d.Rules) > 0 || (d.Headers.AliasRedirect != "" && d.Headers.AliasRedirect != nginx.AliasOff)
}

// renderSiteHTTP renders the parts from a validated state. The cache's http
// half follows the redirect maps in the one per-site file.
func renderSiteHTTP(p nginx.Paths, domain string, rules []nginx.Redirect, h nginx.HeaderConfig, hasCert bool, cr cache.Rendered) (siteHTTPDocs, error) {
	redirects, err := nginx.RenderRedirectsBlock(domain, rules, h)
	if err != nil {
		return siteHTTPDocs{}, err
	}
	headers, err := nginx.RenderHeadersBlock(domain, h, hasCert)
	if err != nil {
		return siteHTTPDocs{}, err
	}
	file, err := p.RenderSiteHTTP(domain, rules, h, hasCert)
	if err != nil {
		return siteHTTPDocs{}, err
	}
	file = append(file, cr.HTTP...)
	return siteHTTPDocs{Rules: rules, Headers: h, RedirectsBlock: redirects, HeadersBlock: headers, Cache: cr, File: file}, nil
}

// storedSiteHTTP renders a site's stored state, for the whole-file renders and
// the boot reconcile.
func (m *Manager) storedSiteHTTP(ctx context.Context, s Site) (siteHTTPDocs, error) {
	rules, h, err := loadSiteHTTP(ctx, m.st.DB(), s.Domain)
	if err != nil {
		return siteHTTPDocs{}, err
	}
	hasCert, err := m.hasCert(ctx, s.Domain)
	if err != nil {
		return siteHTTPDocs{}, err
	}
	cr, err := m.renderCache(ctx, s)
	if err != nil {
		return siteHTTPDocs{}, err
	}
	return renderSiteHTTP(m.p, s.Domain, rules, h, hasCert, cr)
}

// hasCert reports whether the site has a certificate, which HSTS needs.
func (m *Manager) hasCert(ctx context.Context, domain string) (bool, error) {
	if m.tls == nil {
		return false, nil
	}
	_, ok, err := m.tls.Lookup(ctx, domain)
	if err != nil {
		return false, fmt.Errorf("sites: look up the certificate of %s: %w", domain, err)
	}
	return ok, nil
}

// checkInvalid turns a validation error of the nginx package into the sites one,
// so the HTTP layer answers it the same way as every other bad input, naming the
// field (and the row, for a list).
func checkInvalid(err error) error {
	if ce, ok := nginx.AsCheckError(err); ok {
		msg := ce.Msg
		if ce.Row > 0 {
			msg = fmt.Sprintf("row %d: %s", ce.Row, ce.Msg)
		}
		return invalid(ce.Field, "%s", msg)
	}
	return err
}

// loadSiteHTTP reads a site's stored redirect rules and headers.
func loadSiteHTTP(ctx context.Context, q queryer, domain string) ([]nginx.Redirect, nginx.HeaderConfig, error) {
	rules, err := loadRedirects(ctx, q, domain)
	if err != nil {
		return nil, nginx.HeaderConfig{}, err
	}
	h, err := loadHeaders(ctx, q, domain)
	if err != nil {
		return nil, nginx.HeaderConfig{}, err
	}
	return rules, h, nil
}

func loadRedirects(ctx context.Context, q queryer, domain string) ([]nginx.Redirect, error) {
	rows, err := q.QueryContext(ctx, `SELECT kind, source, target, code, keep_query, note FROM site_redirects WHERE domain = ? ORDER BY position`, domain)
	if err != nil {
		return nil, fmt.Errorf("sites: read the redirects of %s: %w", domain, err)
	}
	defer func() { _ = rows.Close() }()
	var out []nginx.Redirect
	for rows.Next() {
		var r nginx.Redirect
		var kind string
		var keep int
		if err := rows.Scan(&kind, &r.Source, &r.Target, &r.Code, &keep, &r.Note); err != nil {
			return nil, fmt.Errorf("sites: read the redirects of %s: %w", domain, err)
		}
		r.Kind = nginx.RedirectKind(kind)
		r.KeepQuery = keep != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func loadHeaders(ctx context.Context, q queryer, domain string) (nginx.HeaderConfig, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT json FROM site_headers WHERE domain = ?`, domain).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nginx.HeaderConfig{}, nil
	}
	if err != nil {
		return nginx.HeaderConfig{}, fmt.Errorf("sites: read the headers of %s: %w", domain, err)
	}
	var h nginx.HeaderConfig
	if err := json.Unmarshal([]byte(raw), &h); err != nil {
		return nginx.HeaderConfig{}, fmt.Errorf("sites: the stored headers of %s are unreadable: %w", domain, err)
	}
	return h, nil
}

// storeSiteHTTP replaces a site's rules and its headers document.
func storeSiteHTTP(ctx context.Context, tx *sql.Tx, domain string, rules []nginx.Redirect, h nginx.HeaderConfig) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM site_redirects WHERE domain = ?`, domain); err != nil {
		return fmt.Errorf("sites: clear the redirects of %s: %w", domain, err)
	}
	for i, r := range rules {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO site_redirects (domain, position, kind, source, target, code, keep_query, note) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			domain, i+1, string(r.Kind), r.Source, r.Target, r.Code, boolInt(r.KeepQuery), r.Note); err != nil {
			return fmt.Errorf("sites: store a redirect of %s: %w", domain, err)
		}
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("sites: encode the headers of %s: %w", domain, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO site_headers (domain, json) VALUES (?, ?)`, domain, string(raw)); err != nil {
		return fmt.Errorf("sites: store the headers of %s: %w", domain, err)
	}
	return nil
}
