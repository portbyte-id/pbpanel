package httpapi

import (
	"context"
	"net/http"

	"github.com/portbyte-id/server-panel/internal/jobs"
	"github.com/portbyte-id/server-panel/internal/sites"
)

// Per-site isolation routes (docs/design/site-isolation-plan.md §4.3). Isolating
// and removing isolation move files, so they run as jobs; the state and the
// hardened switch answer at once.

// isolationView is one site's isolation state as the API shows it.
type isolationView struct {
	sites.IsolationState
	// Available is false on a host where isolation is not configured; the
	// page then shows the state and no action.
	Available bool `json:"available"`
}

type isolationActionRequest struct {
	// Action is "isolate" or "remove".
	Action string `json:"action"`
}

type isolationHardenedRequest struct {
	Hardened *bool `json:"hardened"`
}

// isolationSummary is one PHP site's isolation, for the banner and the list.
type isolationSummary struct {
	Domain   string `json:"domain"`
	Isolated bool   `json:"isolated"`
	State    string `json:"state"`
}

func (s *server) isolationRoutes(mux *http.ServeMux, h func(func(*NginxDeps, http.ResponseWriter, *http.Request)) http.Handler) {
	mux.Handle("GET /api/sites/isolation", h(s.handleIsolationSummary))
	mux.Handle("GET /api/sites/{domain}/isolation", h(s.handleGetIsolation))
	mux.Handle("POST /api/sites/{domain}/isolation", h(s.handleIsolationAction))
	mux.Handle("PUT /api/sites/{domain}/isolation", h(s.handlePutIsolation))
	mux.Handle("POST /api/sites/{domain}/isolation/fix-ownership", h(s.handleFixOwnership))
}

// handleIsolationSummary lists every PHP site with its isolation state. Only PHP
// sites can be isolated, so the banner counts only those.
func (s *server) handleIsolationSummary(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	list, err := n.Sites.List(r.Context())
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	out := make([]isolationSummary, 0, len(list))
	for _, site := range list {
		if site.PHPVersion == nil {
			continue
		}
		st, err := n.Sites.IsolationOf(r.Context(), site.Domain)
		if err != nil {
			s.writeNginxError(w, r, err)
			return
		}
		out = append(out, isolationSummary{Domain: site.Domain, Isolated: st.Isolated, State: st.State})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleGetIsolation(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	st, err := n.Sites.IsolationOf(r.Context(), r.PathValue("domain"))
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, isolationView{IsolationState: st, Available: n.Sites.IsolationAvailable()})
}

// handleIsolationAction starts the isolate or remove job. The state is checked
// first so an obviously wrong request is a 409 and not a failed job.
func (s *server) handleIsolationAction(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	var req isolationActionRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	domain := r.PathValue("domain")
	st, err := n.Sites.IsolationOf(r.Context(), domain)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	var (
		kind string
		fn   jobs.Func
	)
	switch req.Action {
	case "isolate":
		if st.State != "" {
			writeError(w, http.StatusConflict, errConflict, "the site is already isolated or an isolation is in progress; remove it first")
			return
		}
		kind = "site.isolate"
		fn = func(ctx context.Context, out *jobs.Writer) error {
			return n.Sites.Isolate(ctx, domain, func(line string) { _ = out.Line(line) })
		}
	case "remove":
		if st.State == "" {
			writeError(w, http.StatusConflict, errConflict, "the site is not isolated")
			return
		}
		kind = "site.unisolate"
		fn = func(ctx context.Context, out *jobs.Writer) error {
			return n.Sites.RemoveIsolation(ctx, domain, func(line string) { _ = out.Line(line) })
		}
	default:
		writeError(w, http.StatusBadRequest, errInvalidInput, `action must be "isolate" or "remove"`)
		return
	}
	s.startIsolationJob(w, r, kind, fn)
}

// handlePutIsolation switches the hardened preset of an isolated site.
func (s *server) handlePutIsolation(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	var req isolationHardenedRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	if req.Hardened == nil {
		writeError(w, http.StatusBadRequest, errInvalidInput, "hardened is required")
		return
	}
	domain := r.PathValue("domain")
	if err := n.Sites.SetHardened(r.Context(), domain, *req.Hardened); err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	st, err := n.Sites.IsolationOf(r.Context(), domain)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, isolationView{IsolationState: st, Available: n.Sites.IsolationAvailable()})
}

// handleFixOwnership starts the job that gives a site's tree back to its user.
func (s *server) handleFixOwnership(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	st, err := n.Sites.IsolationOf(r.Context(), domain)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	if !st.Isolated {
		writeError(w, http.StatusConflict, errConflict, "the site is not isolated")
		return
	}
	s.startIsolationJob(w, r, "site.fix_ownership", func(ctx context.Context, out *jobs.Writer) error {
		_, err := n.Sites.FixOwnership(ctx, domain, func(line string) { _ = out.Line(line) })
		return err
	})
}

func (s *server) startIsolationJob(w http.ResponseWriter, r *http.Request, kind string, fn jobs.Func) {
	job, err := s.deps.Jobs.Start(context.WithoutCancel(r.Context()), kind, fn)
	if err != nil {
		writeError(w, http.StatusInternalServerError, errInternal, "could not start the job: "+err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		JobID string   `json:"job_id"`
		Job   jobs.Job `json:"job"`
	}{job.ID, job})
}
