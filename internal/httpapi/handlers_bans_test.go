package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/portbyte-id/server-panel/internal/autoban"
)

type fakeBans struct {
	err     error
	manual  autoban.ManualRequest
	jail    autoban.Jail
	extend  time.Duration
	lifted  string
	logins  []string
	trusted []string
	enabled *bool
}

func (f *fakeBans) Summary(context.Context) (autoban.Summary, error) {
	return autoban.Summary{Enabled: true, Active: map[string]int{}}, f.err
}
func (f *fakeBans) List(context.Context, autoban.ListQuery) ([]autoban.Ban, error) {
	return []autoban.Ban{{ID: 1, Addr: "203.0.113.9/32"}}, f.err
}
func (f *fakeBans) Ban(_ context.Context, r autoban.ManualRequest) (autoban.Ban, error) {
	f.manual = r
	return autoban.Ban{ID: 2}, f.err
}
func (f *fakeBans) Unban(context.Context, int64) error { return f.err }
func (f *fakeBans) Extend(_ context.Context, _ int64, d time.Duration) (autoban.Ban, error) {
	f.extend = d
	return autoban.Ban{}, f.err
}
func (f *fakeBans) MakePermanent(context.Context, int64) (autoban.Ban, error) {
	return autoban.Ban{}, f.err
}
func (f *fakeBans) Report(context.Context, int64) error           { return f.err }
func (f *fakeBans) Jails(context.Context) ([]autoban.Jail, error) { return []autoban.Jail{}, f.err }
func (f *fakeBans) SetJail(_ context.Context, j autoban.Jail) (autoban.Jail, error) {
	f.jail = j
	return j, f.err
}
func (f *fakeBans) SetEnabled(_ context.Context, on bool) error { f.enabled = &on; return f.err }
func (f *fakeBans) LiftAllowed(_ context.Context, a string) error {
	f.lifted = a
	return nil
}
func (f *fakeBans) ObserveLogin(ip string) { f.logins = append(f.logins, ip) }
func (f *fakeBans) Trust(ip string)        { f.trusted = append(f.trusted, ip) }

func banHarness(t *testing.T, f *fakeBans) (*harness, session) {
	t.Helper()
	h := newHarness(t)
	h.deps.Bans, h.deps.Firewall = f, &fakeFirewall{}
	var err error
	if h.handler, err = New(h.deps); err != nil {
		t.Fatal(err)
	}
	return h, h.login()
}

func TestBanRoutesUnavailableAndNeedLogin(t *testing.T) {
	h := newHarness(t)
	s := h.login()
	if rec := h.do(http.MethodGet, "/api/firewall/bans", s.cookie, s.csrf, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no engine: %d", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/api/firewall/bans", "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", rec.Code)
	}
}

func TestBanRoutes(t *testing.T) {
	f := &fakeBans{}
	h, s := banHarness(t, f)
	do := func(method, path string, body any, want int) {
		t.Helper()
		if rec := h.do(method, path, s.cookie, s.csrf, body); rec.Code != want {
			t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body.String(), want)
		}
	}
	do(http.MethodGet, "/api/firewall/bans?state=history&jail=sshd", nil, http.StatusOK)
	do(http.MethodGet, "/api/firewall/bans/summary", nil, http.StatusOK)
	do(http.MethodGet, "/api/firewall/jails", nil, http.StatusOK)
	do(http.MethodPost, "/api/firewall/bans", map[string]any{"addr": "203.0.113.9", "durationSeconds": 3600, "reason": "x"}, http.StatusCreated)
	if f.manual.Duration != time.Hour || f.manual.Addr != "203.0.113.9" {
		t.Fatalf("manual = %+v", f.manual)
	}
	do(http.MethodPost, "/api/firewall/bans/1/extend", map[string]any{"durationSeconds": 60}, http.StatusOK)
	if f.extend != time.Minute {
		t.Fatalf("extend = %v", f.extend)
	}
	do(http.MethodPost, "/api/firewall/bans/1/permanent", map[string]any{}, http.StatusOK)
	do(http.MethodPost, "/api/firewall/bans/1/report", map[string]any{}, http.StatusNoContent)
	do(http.MethodDelete, "/api/firewall/bans/1", nil, http.StatusNoContent)
	do(http.MethodPut, "/api/firewall/jails/waf", map[string]any{"name": "other", "threshold": 3}, http.StatusOK)
	if f.jail.Name != "waf" || f.jail.Threshold != 3 {
		t.Fatalf("jail = %+v", f.jail)
	}
	do(http.MethodPut, "/api/firewall/autoban", map[string]any{"enabled": true}, http.StatusOK)
	if f.enabled == nil || !*f.enabled {
		t.Fatal("not enabled")
	}
	do(http.MethodPost, "/api/firewall/allowlist", map[string]any{"addr": "203.0.113.9"}, http.StatusCreated)
	if f.lifted != "203.0.113.9" {
		t.Fatalf("allow did not lift bans: %q", f.lifted)
	}
	if len(f.trusted) == 0 {
		t.Fatal("authenticated requests were not trusted")
	}
}

func TestBanErrors(t *testing.T) {
	f := &fakeBans{}
	h, s := banHarness(t, f)
	for want, err := range map[int]error{
		http.StatusBadRequest:          &autoban.FieldError{Field: "addr", Msg: "no"},
		http.StatusUnprocessableEntity: &autoban.FieldError{Field: "addr", Msg: "yours", Refused: true},
		http.StatusNotFound:            autoban.ErrNotFound,
		http.StatusConflict:            autoban.ErrAlreadyBanned,
	} {
		f.err = err
		rec := h.do(http.MethodPost, "/api/firewall/bans", s.cookie, s.csrf, map[string]any{"addr": "x"})
		if rec.Code != want {
			t.Errorf("%v: %d, want %d", err, rec.Code, want)
		}
	}
}

func TestFailedLoginIsObserved(t *testing.T) {
	f := &fakeBans{}
	h, _ := banHarness(t, f)
	if len(f.logins) != 0 {
		t.Fatalf("a good login was counted: %v", f.logins)
	}
	h.do(http.MethodPost, "/api/login", "", "", map[string]any{"username": "admin", "password": "wrong-password"})
	if len(f.logins) != 1 {
		t.Fatalf("logins = %v", f.logins)
	}
}
