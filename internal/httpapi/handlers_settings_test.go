package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/portbyte-id/server-panel/internal/settings"
)

func (h *harness) putSettings(s session, writes ...settingWrite) int {
	h.t.Helper()
	rec := h.do(http.MethodPut, "/api/settings", s.cookie, s.csrf, map[string]any{"settings": writes})
	return rec.Code
}

func (h *harness) storedSetting(name string) string {
	h.t.Helper()
	v, err := h.deps.Settings.Str(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return v
}

func TestStoredSecretsAreNeverReturned(t *testing.T) {
	const name, secret = settings.KeyWAFTurnstileSecret, "0x4AAAAAAAsecret"
	h := newHarness(t)
	s := h.login()

	shown := func() string {
		t.Helper()
		rec := h.do(http.MethodGet, "/api/settings", s.cookie, "", nil)
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatal("GET /api/settings returned a stored secret")
		}
		var resp settingsResponse
		h.decode(rec, &resp)
		for _, g := range resp.Groups {
			for _, k := range g.Keys {
				if k.Name == name {
					return k.Value
				}
			}
		}
		t.Fatalf("%s is not listed", name)
		return ""
	}

	if got := shown(); got != "" {
		t.Errorf("an unset secret is shown as %q", got)
	}
	if code := h.putSettings(s, settingWrite{name, secret}); code != http.StatusOK {
		t.Fatalf("set = %d", code)
	}
	if got := shown(); got != secretMask {
		t.Errorf("a stored secret is shown as %q, want the mask", got)
	}

	// Sending the mask back changes nothing, and an edited mask is not a secret.
	if code := h.putSettings(s, settingWrite{name, secretMask}); code != http.StatusOK || h.storedSetting(name) != secret {
		t.Errorf("writing the mask back = %d, stored %q", code, h.storedSetting(name))
	}
	if code := h.putSettings(s, settingWrite{name, secretMask + "x"}); code != http.StatusBadRequest || h.storedSetting(name) != secret {
		t.Errorf("writing an edited mask = %d, stored %q", code, h.storedSetting(name))
	}
	if code := h.putSettings(s, settingWrite{name, ""}); code != http.StatusOK || h.storedSetting(name) != "" {
		t.Errorf("clearing = %d, stored %q", code, h.storedSetting(name))
	}
}

func TestSettingsAuditSaysWhatChanged(t *testing.T) {
	h := newHarness(t)
	s := h.login()

	// The last write is refused, after two were stored.
	if code := h.putSettings(s,
		settingWrite{"login.max_attempts", "8"},
		settingWrite{settings.KeyWAFTurnstileSecret, "0x4AAAAAAAsecret"},
		settingWrite{"panel.port", "nope"},
	); code != http.StatusBadRequest {
		t.Fatalf("status = %d", code)
	}

	var detail string
	if err := h.store.DB().QueryRow(`SELECT detail FROM audit_log ORDER BY id DESC LIMIT 1`).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Settings []string `json:"settings"`
	}
	if err := json.Unmarshal([]byte(detail), &got); err != nil {
		t.Fatal(err)
	}
	if want := "login.max_attempts = 8|waf.turnstile.secret changed"; strings.Join(got.Settings, "|") != want {
		t.Errorf("audited settings = %q, want %q", got.Settings, want)
	}
	if strings.Contains(detail, "0x4AAAAAAAsecret") {
		t.Errorf("the secret reached the audit log: %s", detail)
	}
}
