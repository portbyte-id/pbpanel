package httpapi

import (
	"context"
	"net/http"
	"strings"
	"sync"

	"github.com/portbyte-id/server-panel/internal/audit"
)

// statusRecorder captures the status code a handler chose so the audit
// middleware can record the outcome. It passes every other method straight
// through, so wrapping does not cost a handler anything it needs (flushing,
// hijacking, streaming).
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer, which is
// what the SSE handler in internal/jobs uses to flush.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *statusRecorder) code() int {
	if r.status == 0 {
		return http.StatusOK
	}
	return r.status
}

const (
	// loginPath is the one unsafe route that does anything without a session.
	loginPath = "/api/login"

	// maxAuditPath caps the URL path kept in an entry. No route the panel serves
	// comes near it; without a cap a client decides how big a row is.
	maxAuditPath = 1024
)

// withAudit records every request that could have changed state: every unsafe
// method made with a session, successful or not, and every login. Reads are not
// audited, because the trail exists to answer "who changed this", and logging
// every poll would bury that answer.
//
// Any other unsafe request without a session is refused before it reaches a
// handler, so it changed nothing. It is not recorded: a stranger could otherwise
// fill the disk with entries.
//
// The panel has one admin account, so a request with a session and a login that
// worked are attributed to it, under its name as stored now. A failed login is
// audit.Anonymous; the username it tried is attacker-supplied and never recorded.
//
// A failed audit write is logged and does not change the response: the action
// already happened.
func (s *server) withAudit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, authed := sessionFrom(r.Context())
		if isSafeMethod(r.Method) || (!authed && r.URL.Path != loginPath) {
			next.ServeHTTP(w, r)
			return
		}

		rec := &statusRecorder{ResponseWriter: w}
		notes := &auditNotes{}
		next.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), auditNotesKey{}, notes)))

		result := audit.Failure
		if rec.code() < http.StatusBadRequest {
			result = audit.Success
		}

		detail := map[string]any{
			"status":     rec.code(),
			"request_id": requestIDFrom(r.Context()),
			"ip":         clientIP(r),
		}
		for k, v := range notes.snapshot() {
			detail[k] = v
		}
		actor := audit.Anonymous
		if authed || result == audit.Success {
			actor = s.currentUsername(r.Context())
		}
		urlPath := auditPath(logPath(r))
		entry := audit.Entry{
			Actor:  actor,
			Action: r.Method + " " + urlPath,
			Target: urlPath,
			Result: result,
			Detail: detail,
		}
		if t := notes.target(); t != "" {
			entry.Target = t
		}
		if err := s.deps.Audit.Write(r.Context(), entry); err != nil {
			s.logger.ErrorContext(r.Context(), "audit write failed",
				"error", err, "action", entry.Action, "request_id", requestIDFrom(r.Context()))
		}
	})
}

// auditPath is a loggable path cut to maxAuditPath bytes.
func auditPath(p string) string {
	if len(p) <= maxAuditPath {
		return p
	}
	return strings.ToValidUTF8(p[:maxAuditPath], "") + "..."
}

type auditNotesKey struct{}

// auditNotes lets a handler add to the audit entry the middleware writes after
// it returns: the path a file operation touched is in the body or the query,
// where the middleware cannot see it without parsing every route's input.
type auditNotes struct {
	mu   sync.Mutex
	m    map[string]any
	targ string
}

func (n *auditNotes) snapshot() map[string]any {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make(map[string]any, len(n.m))
	for k, v := range n.m {
		out[k] = v
	}
	return out
}

func (n *auditNotes) target() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.targ
}

// note records key=value in the request's audit entry. It is a no-op for a
// request that did not pass through the audit middleware (a safe method).
func note(r *http.Request, key string, value any) {
	if n, ok := r.Context().Value(auditNotesKey{}).(*auditNotes); ok {
		n.mu.Lock()
		if n.m == nil {
			n.m = map[string]any{}
		}
		n.m[key] = value
		n.mu.Unlock()
	}
}

// noteTarget replaces the entry's target (by default the URL path) with what
// the request acted on.
func noteTarget(r *http.Request, target string) {
	if n, ok := r.Context().Value(auditNotesKey{}).(*auditNotes); ok {
		n.mu.Lock()
		n.targ = target
		n.mu.Unlock()
	}
}
