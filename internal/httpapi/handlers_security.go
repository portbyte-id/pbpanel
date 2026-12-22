package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/portbyte-id/server-panel/internal/jobs"
	"github.com/portbyte-id/server-panel/internal/security"
)

// SecurityService is the security checks as the routes use them.
// *security.Service implements it; tests substitute a fake.
type SecurityService interface {
	Overview(ctx context.Context) (security.Overview, error)
	Findings(ctx context.Context, status string, family security.Family) ([]security.Finding, error)
	Finding(ctx context.Context, id int64) (security.Finding, error)
	History(ctx context.Context, id int64) ([]security.Event, error)
	Runs(ctx context.Context) ([]security.Run, error)
	Run(ctx context.Context, trigger string, families []security.Family, progress func(string)) error
	Scanning() bool
	Accept(ctx context.Context, id int64, reason string, expires *time.Time, whole bool) error
	Unaccept(ctx context.Context, id int64) error
	Packages(ctx context.Context) (security.PackageList, error)
	AptBusy() bool
	ApplyUpdates(ctx context.Context, securityOnly bool, out io.Writer) error
	SetAutoUpdates(ctx context.Context, enabled bool, out io.Writer) error
	FixSSH(ctx context.Context, f security.Finding, value string) (security.SSHPending, []string, error)
	PendingSSH(ctx context.Context) (*security.SSHPending, error)
	ConfirmSSH(ctx context.Context, token string) error
	RevertSSH(ctx context.Context) error
	Baselines(ctx context.Context) ([]security.SiteBaseline, error)
	Baseline(ctx context.Context, site string, progress func(string)) error
	FixFile(ctx context.Context, f security.Finding) error
}

type securityOverviewResponse struct {
	security.Overview
	SSHPending *security.SSHPending `json:"ssh_pending"`
}

type securityFixResponse struct {
	Job      *jobs.Job            `json:"job,omitempty"`
	Pending  *security.SSHPending `json:"pending,omitempty"`
	Warnings []string             `json:"warnings,omitempty"`
}

// securityRoutes registers the Security page's routes. Without the service they
// answer 503.
func (s *server) securityRoutes(mux *http.ServeMux) {
	h := func(fn func(SecurityService, http.ResponseWriter, *http.Request)) http.Handler {
		return s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.deps.Security == nil {
				writeError(w, http.StatusServiceUnavailable, errUnavailable,
					"security checks are not available on this host; see the daemon log")
				return
			}
			fn(s.deps.Security, w, r)
		}))
	}
	mux.Handle("GET /api/security", h(s.securityOverview))
	mux.Handle("GET /api/security/findings", h(s.securityFindings))
	mux.Handle("GET /api/security/findings/{id}/history", h(s.securityHistory))
	mux.Handle("GET /api/security/runs", h(s.securityRuns))
	mux.Handle("POST /api/security/scan", h(s.securityScan))
	mux.Handle("POST /api/security/findings/{id}/accept", h(s.securityAccept))
	mux.Handle("DELETE /api/security/findings/{id}/accept", h(s.securityUnaccept))
	mux.Handle("POST /api/security/findings/{id}/fix", h(s.securityFix))
	mux.Handle("GET /api/security/updates", h(s.securityUpdates))
	mux.Handle("POST /api/security/updates/apply", h(s.securityApply))
	mux.Handle("PUT /api/security/unattended", h(s.securityUnattended))
	mux.Handle("POST /api/security/ssh/confirm", h(s.securitySSHConfirm))
	mux.Handle("POST /api/security/ssh/revert", h(s.securitySSHRevert))
	mux.Handle("GET /api/security/integrity", h(s.securityIntegrity))
	mux.Handle("POST /api/security/integrity/{site}/baseline", h(s.securityBaseline))
}

func (s *server) securityFail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, security.ErrNotFound):
		writeError(w, http.StatusNotFound, errNotFound, err.Error())
	case errors.Is(err, security.ErrInvalid):
		writeError(w, http.StatusBadRequest, errInvalidInput, err.Error())
	case errors.Is(err, security.ErrLockout), errors.Is(err, security.ErrNoFix):
		writeError(w, http.StatusUnprocessableEntity, errInvalidRule, err.Error())
	case errors.Is(err, security.ErrBusy), errors.Is(err, security.ErrAptBusy),
		errors.Is(err, security.ErrSSHPending), errors.Is(err, security.ErrNoSSHPending),
		errors.Is(err, security.ErrSSHToken), errors.Is(err, security.ErrSSHExpired):
		writeError(w, http.StatusConflict, errConflict, err.Error())
	case errors.Is(err, security.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, errUnavailable, err.Error())
	default:
		s.writeInternal(w, r, err)
	}
}

func securityID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeError(w, http.StatusNotFound, errNotFound, "no such finding")
		return 0, false
	}
	return id, true
}

func securityBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := decodeJSON(w, r, v); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return false
	}
	return true
}

// securityJob starts fn as a job that outlives the request.
func (s *server) securityJob(w http.ResponseWriter, r *http.Request, kind string, fn jobs.Func) {
	job, err := s.deps.Jobs.Start(context.WithoutCancel(r.Context()), kind, fn)
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, securityFixResponse{Job: &job})
}

func jobProgress(out *jobs.Writer) func(string) {
	return func(line string) { _ = out.Line(line) }
}

// jobLines turns a command's output stream into job output lines.
type jobLines struct {
	out  *jobs.Writer
	rest []byte
}

func (l *jobLines) Write(p []byte) (int, error) {
	l.rest = append(l.rest, p...)
	for {
		i := bytes.IndexByte(l.rest, '\n')
		if i < 0 {
			return len(p), nil
		}
		_ = l.out.Line(string(l.rest[:i]))
		l.rest = l.rest[i+1:]
	}
}

// flush writes a last line that ended without a newline.
func (l *jobLines) flush() {
	if len(l.rest) > 0 {
		_ = l.out.Line(string(l.rest))
		l.rest = nil
	}
}

func (s *server) securityOverview(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	ov, err := sec.Overview(r.Context())
	if err != nil {
		s.securityFail(w, r, err)
		return
	}
	pending, err := sec.PendingSSH(r.Context())
	if err != nil {
		s.securityFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, securityOverviewResponse{Overview: ov, SSHPending: pending})
}

func (s *server) securityFindings(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	if status != "" && status != "open" && status != "resolved" {
		writeError(w, http.StatusBadRequest, errBadRequest, "status must be open or resolved")
		return
	}
	out, err := sec.Findings(r.Context(), status, security.Family(r.URL.Query().Get("family")))
	if err != nil {
		s.securityFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"findings": out})
}

func (s *server) securityHistory(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	id, ok := securityID(w, r)
	if !ok {
		return
	}
	out, err := sec.History(r.Context(), id)
	if err != nil {
		s.securityFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out})
}

func (s *server) securityRuns(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	out, err := sec.Runs(r.Context())
	if err != nil {
		s.securityFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": out})
}

func (s *server) securityScan(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	var in struct {
		Families []security.Family `json:"families"`
	}
	if !securityBody(w, r, &in) {
		return
	}
	for _, f := range in.Families {
		if !slices.Contains(security.Families, f) {
			writeError(w, http.StatusBadRequest, errInvalidInput, fmt.Sprintf("unknown family %q", f))
			return
		}
	}
	if sec.Scanning() {
		s.securityFail(w, r, security.ErrBusy)
		return
	}
	note(r, "action", "security.scan")
	s.securityJob(w, r, "security.scan", func(ctx context.Context, out *jobs.Writer) error {
		return sec.Run(ctx, "manual", in.Families, jobProgress(out))
	})
}

func (s *server) securityAccept(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	id, ok := securityID(w, r)
	if !ok {
		return
	}
	var in struct {
		Reason    string     `json:"reason"`
		ExpiresAt *time.Time `json:"expires_at"`
		Whole     bool       `json:"whole"`
	}
	if !securityBody(w, r, &in) {
		return
	}
	note(r, "action", "security.accept")
	noteTarget(r, r.PathValue("id"))
	if err := sec.Accept(r.Context(), id, in.Reason, in.ExpiresAt, in.Whole); err != nil {
		s.securityFail(w, r, err)
		return
	}
	s.securityReturnFinding(sec, w, r, id)
}

func (s *server) securityUnaccept(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	id, ok := securityID(w, r)
	if !ok {
		return
	}
	note(r, "action", "security.unaccept")
	noteTarget(r, r.PathValue("id"))
	if err := sec.Unaccept(r.Context(), id); err != nil {
		s.securityFail(w, r, err)
		return
	}
	s.securityReturnFinding(sec, w, r, id)
}

func (s *server) securityReturnFinding(sec SecurityService, w http.ResponseWriter, r *http.Request, id int64) {
	f, err := sec.Finding(r.Context(), id)
	if err != nil {
		s.securityFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (s *server) securityFix(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	id, ok := securityID(w, r)
	if !ok {
		return
	}
	var in struct {
		// Value chooses between two safe settings, for root login.
		Value string `json:"value"`
	}
	if !securityBody(w, r, &in) {
		return
	}
	f, err := sec.Finding(r.Context(), id)
	if err != nil {
		s.securityFail(w, r, err)
		return
	}
	if f.Status != "open" {
		writeError(w, http.StatusConflict, errConflict, "that finding is already resolved; reload the page")
		return
	}
	note(r, "action", "security.fix")
	noteTarget(r, f.Check+" "+f.Target)
	switch f.Fix {
	case security.FixUpdatesAll, security.FixUpdatesSecurity:
		s.startApply(sec, w, r, f.Fix == security.FixUpdatesSecurity)
	case security.FixUnattended:
		s.startUnattended(sec, w, r, true)
	case security.FixBaseline:
		s.startBaseline(sec, w, r, f.Target)
	case security.FixSSH:
		p, warnings, err := sec.FixSSH(r.Context(), f, in.Value)
		if err != nil {
			s.securityFail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, securityFixResponse{Pending: &p, Warnings: warnings})
	case security.FixChmod, security.FixChown, security.FixAcceptFile:
		if err := sec.FixFile(r.Context(), f); err != nil {
			s.securityFail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, securityFixResponse{})
	default:
		s.securityFail(w, r, security.ErrNoFix)
	}
}

func (s *server) startApply(sec SecurityService, w http.ResponseWriter, r *http.Request, securityOnly bool) {
	if sec.AptBusy() {
		s.securityFail(w, r, security.ErrAptBusy)
		return
	}
	s.securityJob(w, r, "security.updates", func(ctx context.Context, out *jobs.Writer) error {
		lines := &jobLines{out: out}
		defer lines.flush()
		return sec.ApplyUpdates(ctx, securityOnly, lines)
	})
}

func (s *server) startUnattended(sec SecurityService, w http.ResponseWriter, r *http.Request, enabled bool) {
	if sec.AptBusy() {
		s.securityFail(w, r, security.ErrAptBusy)
		return
	}
	s.securityJob(w, r, "security.unattended", func(ctx context.Context, out *jobs.Writer) error {
		lines := &jobLines{out: out}
		defer lines.flush()
		return sec.SetAutoUpdates(ctx, enabled, lines)
	})
}

func (s *server) startBaseline(sec SecurityService, w http.ResponseWriter, r *http.Request, site string) {
	s.securityJob(w, r, "security.baseline", func(ctx context.Context, out *jobs.Writer) error {
		return sec.Baseline(ctx, site, jobProgress(out))
	})
}

func (s *server) securityUpdates(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	out, err := sec.Packages(r.Context())
	if err != nil {
		s.securityFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) securityApply(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	var in struct {
		SecurityOnly bool `json:"security_only"`
	}
	if !securityBody(w, r, &in) {
		return
	}
	note(r, "action", "security.updates.apply")
	s.startApply(sec, w, r, in.SecurityOnly)
}

func (s *server) securityUnattended(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if !securityBody(w, r, &in) {
		return
	}
	note(r, "action", "security.unattended")
	s.startUnattended(sec, w, r, in.Enabled)
}

func (s *server) securitySSHConfirm(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if !securityBody(w, r, &in) {
		return
	}
	note(r, "action", "security.ssh.confirm")
	if err := sec.ConfirmSSH(r.Context(), in.Token); err != nil {
		s.securityFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, securityFixResponse{})
}

func (s *server) securitySSHRevert(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	note(r, "action", "security.ssh.revert")
	if err := sec.RevertSSH(r.Context()); err != nil {
		s.securityFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, securityFixResponse{})
}

func (s *server) securityIntegrity(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	out, err := sec.Baselines(r.Context())
	if err != nil {
		s.securityFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sites": out})
}

func (s *server) securityBaseline(sec SecurityService, w http.ResponseWriter, r *http.Request) {
	site := r.PathValue("site")
	sites, err := sec.Baselines(r.Context())
	if err != nil {
		s.securityFail(w, r, err)
		return
	}
	if !slices.ContainsFunc(sites, func(b security.SiteBaseline) bool { return b.Site == site }) {
		writeError(w, http.StatusNotFound, errNotFound, "no site with a web root has that name")
		return
	}
	note(r, "action", "security.baseline")
	noteTarget(r, site)
	s.startBaseline(sec, w, r, site)
}
