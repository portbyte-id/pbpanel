//go:build linux

package httpapi

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/portbyte-id/server-panel/internal/fm"
	"github.com/portbyte-id/server-panel/internal/secretbox"
)

func newShareHarness(t *testing.T) (*fmHarness, *time.Time, string) {
	t.Helper()
	h := newHarness(t)
	root := t.TempDir()
	work := filepath.Join(root, "work")
	panel := filepath.Join(root, "panel")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(bytes.Repeat([]byte{4}, secretbox.MasterKeySize))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	svc, err := fm.New(fm.Options{Store: h.store, PanelDir: panel, Box: box, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	h.deps.Files = svc
	if h.handler, err = New(h.deps); err != nil {
		t.Fatal(err)
	}
	return &fmHarness{harness: h, s: h.login(), work: work, svc: svc}, &now, panel
}

// public fetches a link as a stranger would: no cookie, no CSRF token.
func (h *fmHarness) public(token string) (int, string, http.Header) {
	h.t.Helper()
	rec := h.do(http.MethodGet, "/s/"+token, "", "", nil)
	return rec.Code, rec.Body.String(), rec.Header()
}

func (h *fmHarness) share(path string, expiresIn int) (string, string) {
	h.t.Helper()
	code, out := h.call(http.MethodPost, "/api/fm/shares", map[string]any{"path": path, "expires_in": expiresIn})
	if code != http.StatusCreated {
		h.t.Fatalf("share %s = %d %v", path, code, out)
	}
	return out["id"].(string), out["token"].(string)
}

func TestShareLinkDownloadListAndRevoke(t *testing.T) {
	h, _, _ := newShareHarness(t)
	if err := os.WriteFile(h.p("report.txt"), []byte("quarterly"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, token := h.share(h.p("report.txt"), 0)
	if len(token) != 43 || strings.Contains(token, "report") {
		t.Fatalf("token %q should be 43 random characters", token)
	}

	code, body, header := h.public(token)
	if code != http.StatusOK || body != "quarterly" {
		t.Fatalf("public = %d %q", code, body)
	}
	if got := header.Get("Content-Disposition"); got != `attachment; filename=report.txt` {
		t.Errorf("disposition = %q", got)
	}
	if header.Get("Cache-Control") != "no-store" || header.Get("Content-Type") != "application/octet-stream" {
		t.Errorf("headers = %v", header)
	}

	// Only the hash and a sealed copy are stored.
	var hash, sealed string
	if err := h.store.DB().QueryRow(`SELECT token_hash, token_sealed FROM fm_shares`).Scan(&hash, &sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(hash+sealed, token) {
		t.Error("the token is stored in the clear")
	}

	code, out := h.call(http.MethodGet, "/api/fm/shares", nil)
	shares, _ := out["shares"].([]any)
	if code != http.StatusOK || len(shares) != 1 {
		t.Fatalf("list = %d %v", code, out)
	}
	if got := shares[0].(map[string]any); got["token"] != token || got["downloads"] != float64(1) {
		t.Errorf("listed share = %v", got)
	}

	if code, out := h.call(http.MethodDelete, "/api/fm/shares/"+id, nil); code != http.StatusNoContent {
		t.Fatalf("revoke = %d %v", code, out)
	}
	if code, _, _ := h.public(token); code != http.StatusNotFound {
		t.Errorf("revoked link = %d", code)
	}
	if code, _ := h.call(http.MethodDelete, "/api/fm/shares/"+id, nil); code != http.StatusNotFound {
		t.Errorf("revoke again = %d", code)
	}
}

func TestShareLinkExpiresAndRefusesBadTargets(t *testing.T) {
	h, now, panel := newShareHarness(t)
	for name, content := range map[string]string{"a.txt": "a", "secret.txt": "s"} {
		if err := os.WriteFile(h.p(name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, token := h.share(h.p("a.txt"), 60)
	*now = now.Add(59 * time.Second)
	if code, _, _ := h.public(token); code != http.StatusOK {
		t.Errorf("before expiry = %d", code)
	}
	*now = now.Add(time.Second)
	if code, _, _ := h.public(token); code != http.StatusNotFound {
		t.Errorf("at expiry = %d", code)
	}

	// A shared file swapped for a link to another one serves nothing.
	_, token = h.share(h.p("a.txt"), 0)
	if err := os.Remove(h.p("a.txt")); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := h.public(token); code != http.StatusNotFound {
		t.Errorf("deleted file = %d", code)
	}
	if err := os.Symlink(h.p("secret.txt"), h.p("a.txt")); err != nil {
		t.Fatal(err)
	}
	if code, body, _ := h.public(token); code != http.StatusNotFound || strings.TrimSpace(body) != "This link is not available." {
		t.Errorf("swapped for a symlink = %d %q", code, body)
	}

	// The panel's own files, folders and bad lifetimes are refused.
	key := filepath.Join(panel, "secret.key")
	if err := os.WriteFile(key, []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(key, h.p("innocent")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path      string
		expiresIn int64
		want      int
	}{
		{key, 0, http.StatusForbidden},
		{h.p("innocent"), 0, http.StatusForbidden},
		{h.work, 0, http.StatusBadRequest},
		{h.p("nope"), 0, http.StatusNotFound},
		{h.p("secret.txt"), -1, http.StatusBadRequest},
		{h.p("secret.txt"), 1 << 62, http.StatusBadRequest},
	} {
		code, out := h.call(http.MethodPost, "/api/fm/shares", map[string]any{"path": tc.path, "expires_in": tc.expiresIn})
		if code != tc.want {
			t.Errorf("share %s for %d = %d %v, want %d", tc.path, tc.expiresIn, code, out, tc.want)
		}
	}

	if code, _, _ := h.public("not-a-real-token"); code != http.StatusNotFound {
		t.Errorf("unknown token = %d", code)
	}
}

func TestShareRoutesNeedAuthAndASecretKey(t *testing.T) {
	h := newFMHarness(t) // no secretbox
	if rec := h.do(http.MethodGet, "/api/fm/shares", "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("list without a session = %d", rec.Code)
	}
	if rec := h.do(http.MethodPost, "/api/fm/shares", h.s.cookie, "", map[string]any{"path": "/x"}); rec.Code != http.StatusForbidden {
		t.Errorf("create without CSRF = %d", rec.Code)
	}
	if err := os.WriteFile(h.p("a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := h.call(http.MethodPost, "/api/fm/shares", map[string]any{"path": h.p("a.txt")}); code != http.StatusServiceUnavailable {
		t.Errorf("create without a secret key = %d %v", code, out)
	}
}
