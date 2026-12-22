package httpapi

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/portbyte-id/server-panel/internal/backup"
	"github.com/portbyte-id/server-panel/internal/secretbox"
)

// fixedSettings answers the settings a backup reads.
type fixedSettings struct{ dir string }

func (f fixedSettings) Str(context.Context, string) (string, error) { return f.dir, nil }
func (f fixedSettings) Int(context.Context, string) (int, error)    { return 3, nil }

// backupHarness is a panel with the real backup service over a temp directory.
func backupHarness(t *testing.T) (*harness, session) {
	t.Helper()
	h := newHarness(t)
	box, err := secretbox.New(make([]byte, secretbox.MasterKeySize))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "backups")
	svc, err := backup.New(backup.Options{Store: h.deps.Store, Settings: fixedSettings{dir}, Box: box, ScryptLogN: 10})
	if err != nil {
		t.Fatal(err)
	}
	h.deps.Backups = svc
	handler, err := New(h.deps)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h.handler = handler
	return h, h.login()
}

func TestBackupRoutesNeedASession(t *testing.T) {
	h, _ := backupHarness(t)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/backups/key"},
		{http.MethodPut, "/api/backups/key"},
		{http.MethodGet, "/api/backups/archives"},
		{http.MethodGet, "/api/backups/archives/1/download"},
		{http.MethodDelete, "/api/backups/archives/1"},
		{http.MethodPost, "/api/backups/run"},
	} {
		if rec := h.do(c.method, c.path, "", "", nil); rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
			t.Errorf("%s %s without a session = %d", c.method, c.path, rec.Code)
		}
	}
}

func TestBackupKeyAndPlan(t *testing.T) {
	h, s := backupHarness(t)
	call := func(method, path string, body any) (int, map[string]any) {
		rec := h.do(method, path, s.cookie, s.csrf, body)
		out := map[string]any{}
		h.decode(rec, &out)
		return rec.Code, out
	}

	if code, out := call(http.MethodGet, "/api/backups/key", nil); code != 200 || out["set"] != false {
		t.Fatalf("key = %d %v", code, out)
	}
	if code, _ := call(http.MethodPost, "/api/backups/run", nil); code != http.StatusConflict {
		t.Fatalf("run without a passphrase = %d", code)
	}
	code, out := call(http.MethodPut, "/api/backups/key",
		map[string]string{"passphrase": "correct horse battery", "confirm": "something else here"})
	if code != 422 || out["field"] != "confirm" {
		t.Fatalf("mismatch = %d %v", code, out)
	}
	code, out = call(http.MethodPut, "/api/backups/key",
		map[string]string{"passphrase": "correct horse battery", "confirm": "correct horse battery"})
	if code != 200 || out["set"] != true {
		t.Fatalf("set = %d %v", code, out)
	}
	code, out = call(http.MethodPost, "/api/backups/key/check", map[string]string{"passphrase": "wrong wrong wrong"})
	if code != 422 || out["field"] != "passphrase" {
		t.Fatalf("wrong passphrase = %d %v", code, out)
	}

	plan := map[string]any{"schedule": "0 1 * * *", "keep_daily": 3, "keep_weekly": 0, "keep_monthly": 0, "enabled": true}
	if code, out := call(http.MethodPut, "/api/backups/plan", plan); code != 200 {
		t.Fatalf("plan = %d %v", code, out)
	}
	plan["schedule"] = "never"
	if code, _ := call(http.MethodPut, "/api/backups/plan", plan); code != 422 {
		t.Fatalf("bad schedule = %d", code)
	}
	if code, _ := call(http.MethodDelete, "/api/backups/archives/999", nil); code != 404 {
		t.Fatalf("delete missing = %d", code)
	}
	if code, out := call(http.MethodGet, "/api/backups/archives", nil); code != 200 || out["archives"] == nil {
		t.Fatalf("archives = %d %v", code, out)
	}
}
