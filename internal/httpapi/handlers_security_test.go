package httpapi

import (
	"context"
	"net/http"
	"testing"

	"github.com/portbyte-id/server-panel/internal/security"
)

type fakeSecurity struct {
	SecurityService // unused methods panic
	finding         security.Finding
	err             error
	scanning, busy  bool
	ran             chan []security.Family
	fixedFile       bool
}

func (f *fakeSecurity) Overview(context.Context) (security.Overview, error) {
	return security.Overview{Findings: []security.Finding{}}, f.err
}
func (f *fakeSecurity) PendingSSH(context.Context) (*security.SSHPending, error) { return nil, nil }
func (f *fakeSecurity) Finding(context.Context, int64) (security.Finding, error) {
	return f.finding, f.err
}
func (f *fakeSecurity) Scanning() bool { return f.scanning }
func (f *fakeSecurity) AptBusy() bool  { return f.busy }
func (f *fakeSecurity) Run(_ context.Context, _ string, fam []security.Family, _ func(string)) error {
	f.ran <- fam
	return nil
}
func (f *fakeSecurity) FixSSH(context.Context, security.Finding, string) (security.SSHPending, []string, error) {
	return security.SSHPending{Token: "t"}, []string{"w"}, f.err
}
func (f *fakeSecurity) FixFile(context.Context, security.Finding) error {
	f.fixedFile = true
	return nil
}
func (f *fakeSecurity) Baselines(context.Context) ([]security.SiteBaseline, error) {
	return []security.SiteBaseline{{Site: "a.test"}}, nil
}

func securityHarness(t *testing.T, f *fakeSecurity) (*harness, session) {
	t.Helper()
	h := newHarness(t)
	h.deps.Security = f
	var err error
	if h.handler, err = New(h.deps); err != nil {
		t.Fatal(err)
	}
	return h, h.login()
}

func TestSecurityRoutesUnavailableAndNeedLogin(t *testing.T) {
	h := newHarness(t)
	s := h.login()
	if rec := h.do(http.MethodGet, "/api/security", s.cookie, s.csrf, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no service: %d", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/api/security", "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", rec.Code)
	}
}

func TestSecurityScanAndFix(t *testing.T) {
	f := &fakeSecurity{ran: make(chan []security.Family, 1)}
	h, s := securityHarness(t, f)
	do := func(method, path string, body any, want int) {
		t.Helper()
		if rec := h.do(method, path, s.cookie, s.csrf, body); rec.Code != want {
			t.Errorf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body.String(), want)
		}
	}
	do(http.MethodGet, "/api/security", nil, http.StatusOK)
	do(http.MethodPost, "/api/security/scan", map[string]any{"families": []string{"bogus"}}, http.StatusBadRequest)
	do(http.MethodPost, "/api/security/scan", map[string]any{"families": []string{"ssh"}}, http.StatusAccepted)
	if got := <-f.ran; len(got) != 1 || got[0] != security.FamilySSH {
		t.Errorf("scanned %v", got)
	}
	f.scanning = true
	do(http.MethodPost, "/api/security/scan", map[string]any{}, http.StatusConflict)

	fix := "/api/security/findings/1/fix"
	f.finding = security.Finding{ID: 1, Status: "resolved", Fix: security.FixSSH}
	do(http.MethodPost, fix, map[string]any{}, http.StatusConflict)
	f.finding.Status, f.finding.Fix = "open", ""
	do(http.MethodPost, fix, map[string]any{}, http.StatusUnprocessableEntity)
	f.finding.Fix = security.FixSSH
	do(http.MethodPost, fix, map[string]any{}, http.StatusOK)
	f.finding.Fix = security.FixChmod
	do(http.MethodPost, fix, map[string]any{}, http.StatusOK)
	if !f.fixedFile {
		t.Error("the file fix did not run")
	}
	f.finding.Fix, f.busy = security.FixUpdatesAll, true
	do(http.MethodPost, fix, map[string]any{}, http.StatusConflict)
	do(http.MethodPost, "/api/security/integrity/other.test/baseline", map[string]any{}, http.StatusNotFound)
	do(http.MethodPost, "/api/security/findings/abc/fix", map[string]any{}, http.StatusNotFound)

	f.err = security.ErrNotFound
	do(http.MethodPost, fix, map[string]any{}, http.StatusNotFound)
}
