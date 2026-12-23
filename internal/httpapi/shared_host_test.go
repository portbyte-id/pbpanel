package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/portbyte-id/server-panel/internal/auth"
)

const (
	siteName = "shop.example.net"
	panelIP  = "203.0.113.5:8443"
	backend  = "http://127.0.0.1:3000"
)

func (h *harness) tryLogin(host string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.hostRequest(host, http.MethodPost, "/api/login", "", "",
		map[string]string{"username": testUser, "password": testPassword})
}

// A session cookie opened on a site's name would be sent to that site.
func TestLoginIsRefusedOnAHostedAppsName(t *testing.T) {
	h := newNginxHarness(t)
	h.mustCreate(map[string]any{"domain": siteName, "aliases": []string{"www." + siteName}, "kind": "proxy", "proxy_target": backend})
	h.mustCreate(map[string]any{"domain": "static.example.net", "kind": "static"})

	for _, host := range []string{siteName + ":8443", "SHOP.example.net.:8443", "www." + siteName + ":8443"} {
		rec := h.tryLogin(host)
		if rec.Code != http.StatusConflict || h.errorEnvelopeOf(rec).Error != errSharedHost {
			t.Errorf("login on %s = %d %s, want 409 %s", host, rec.Code, rec.Body, errSharedHost)
		}
		if len(rec.Result().Cookies()) != 0 {
			t.Errorf("login on %s set a cookie", host)
		}
	}
	for _, host := range []string{panelIP, "panel.example.net:8443", "static.example.net:8443"} {
		if rec := h.tryLogin(host); rec.Code != http.StatusOK {
			t.Errorf("login on %s = %d %s, want 200", host, rec.Code, rec.Body)
		}
	}

	h.bindDomain(siteName)
	if rec := h.tryLogin(siteName); !strings.Contains(rec.Body.String(), "pbp domain-binding remove") {
		t.Errorf("a panel bound to a site's name does not say how to recover: %s", rec.Body)
	}
}

// A session that already exists on the name, from before the site or an upgrade,
// is ended the first time it is seen there.
func TestASessionOnAHostedAppsNameIsRevoked(t *testing.T) {
	h := newNginxHarness(t)
	s := h.loginOn(siteName)
	h.mustCreate(map[string]any{"domain": siteName, "kind": "proxy", "proxy_target": backend})

	rec := h.hostRequest(siteName+":8443", http.MethodGet, "/api/me", s.cookie, "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("session on a site's name = %d, want 401", rec.Code)
	}
	if c := rec.Result().Cookies(); len(c) != 1 || c[0].MaxAge >= 0 {
		t.Errorf("the cookie was not cleared: %v", c)
	}
	if _, err := h.deps.Auth.Sessions().Lookup(context.Background(), s.cookie); err != auth.ErrNoSession {
		t.Errorf("the session still exists: %v", err)
	}
	if rec := h.hostRequest(panelIP, http.MethodGet, "/api/me", h.s.cookie, "", nil); rec.Code != http.StatusOK {
		t.Errorf("a session on another host = %d, want 200", rec.Code)
	}
}

// A site proxying to the panel reaches it over loopback under the site's name.
func TestASiteInFrontOfThePanelStillWorks(t *testing.T) {
	h := newNginxHarness(t)
	h.mustCreate(map[string]any{"domain": siteName, "kind": "proxy", "proxy_target": "https://127.0.0.1:8443"})

	send := func(method, path, cookie, csrf, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://"+siteName+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:40000"
		req.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookie})
			req.Header.Set(csrfHeader, csrf)
		}
		rec := httptest.NewRecorder()
		h.handler.ServeHTTP(rec, req)
		return rec
	}
	creds, err := json.Marshal(map[string]string{"username": testUser, "password": testPassword})
	if err != nil {
		t.Fatal(err)
	}
	rec := send(http.MethodPost, "/api/login", "", "", string(creds))
	if rec.Code != http.StatusOK {
		t.Fatalf("login through the proxy = %d %s", rec.Code, rec.Body)
	}
	var resp loginResponse
	h.decode(rec, &resp)
	cookie := rec.Result().Cookies()[0].Value
	if rec := send(http.MethodGet, "/api/me", cookie, "", ""); rec.Code != http.StatusOK {
		t.Errorf("session through the proxy = %d", rec.Code)
	}
	if rec := send(http.MethodPut, "/api/sites/"+siteName, cookie, resp.CSRFToken, `{"aliases":["www.shop.example.net"]}`); rec.Code != http.StatusOK {
		t.Errorf("editing the site in front of the panel = %d %s", rec.Code, rec.Body)
	}
}

func TestAnAppCannotTakeThePanelsName(t *testing.T) {
	h := newNginxHarness(t)
	const panel = "panel.example.net"
	h.mustCreate(map[string]any{"domain": siteName, "kind": "proxy", "proxy_target": backend})
	s := h.loginOn(panel)
	h.bindDomain(panel)

	call := func(method, path string, body map[string]any) *httptest.ResponseRecorder {
		return h.hostRequest(panel, method, path, s.cookie, s.csrf, body)
	}
	refused := func(field, method, path string, body map[string]any) {
		t.Helper()
		if rec := call(method, path, body); rec.Code != http.StatusUnprocessableEntity || h.errorEnvelopeOf(rec).Field != field {
			t.Errorf("%s %s %v = %d %s, want 422 on %s", method, path, body, rec.Code, rec.Body, field)
		}
	}
	refused("domain", http.MethodPost, "/api/sites", map[string]any{"domain": "Panel.example.net", "kind": "proxy", "proxy_target": backend})
	refused("domain", http.MethodPost, "/api/sites", map[string]any{"domain": panel, "kind": "php", "php_version": "8.4"})
	refused("aliases", http.MethodPost, "/api/sites", map[string]any{"domain": "b.example.net", "aliases": []string{panel}, "kind": "proxy", "proxy_target": backend})
	refused("aliases", http.MethodPut, "/api/sites/"+siteName, map[string]any{"aliases": []string{panel}})

	// The site the panel's own HTTP-01 certificate needs is allowed, and stays static.
	if rec := call(http.MethodPost, "/api/sites", map[string]any{"domain": panel, "kind": "static"}); rec.Code != http.StatusCreated {
		t.Fatalf("static site on the panel's name = %d %s, want 201", rec.Code, rec.Body)
	}
	refused("domain", http.MethodPut, "/api/sites/"+panel,
		map[string]any{"proxy_routes": []map[string]any{{"path": "/api", "target": backend}}})
	if rec := call(http.MethodGet, "/api/me", nil); rec.Code != http.StatusOK {
		t.Errorf("the session beside a static site = %d, want 200", rec.Code)
	}
}
