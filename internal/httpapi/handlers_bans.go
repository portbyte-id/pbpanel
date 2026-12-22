package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/portbyte-id/server-panel/internal/autoban"
	"github.com/portbyte-id/server-panel/internal/jobs"
)

// BanService is the automatic-ban engine as the routes use it. *autoban.Engine
// implements it; tests substitute a fake.
type BanService interface {
	Summary(ctx context.Context) (autoban.Summary, error)
	List(ctx context.Context, q autoban.ListQuery) ([]autoban.Ban, error)
	Ban(ctx context.Context, r autoban.ManualRequest) (autoban.Ban, error)
	Unban(ctx context.Context, id int64) error
	Extend(ctx context.Context, id int64, d time.Duration) (autoban.Ban, error)
	MakePermanent(ctx context.Context, id int64) (autoban.Ban, error)
	Report(ctx context.Context, id int64) error
	Jails(ctx context.Context) ([]autoban.Jail, error)
	SetJail(ctx context.Context, j autoban.Jail) (autoban.Jail, error)
	SetEnabled(ctx context.Context, on bool) error
	LiftAllowed(ctx context.Context, addr string) error
	// ObserveLogin counts a failed panel login, and Trust spares an address that
	// made an authenticated request.
	ObserveLogin(ip string)
	Trust(ip string)
}

// IPSetInstaller reports whether ipset is on the host and installs it.
type IPSetInstaller interface {
	Installed() bool
	Install(ctx context.Context) error
}

// banRoutes registers the automatic-ban routes. Like the firewall's, they answer
// 503 with the reason on a host without one.
func (s *server) banRoutes(mux *http.ServeMux) {
	h := func(fn func(BanService, http.ResponseWriter, *http.Request)) http.Handler {
		return s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.deps.Bans == nil {
				writeError(w, http.StatusServiceUnavailable, errUnavailable,
					"automatic bans are not available on this host; see the daemon log")
				return
			}
			fn(s.deps.Bans, w, r)
		}))
	}
	mux.Handle("GET /api/firewall/bans", h(s.banList))
	mux.Handle("GET /api/firewall/bans/summary", h(s.banSummary))
	mux.Handle("POST /api/firewall/bans", h(s.banAdd))
	mux.Handle("DELETE /api/firewall/bans/{id}", h(s.banRemove))
	mux.Handle("POST /api/firewall/bans/{id}/extend", h(s.banExtend))
	mux.Handle("POST /api/firewall/bans/{id}/permanent", h(s.banPermanent))
	mux.Handle("POST /api/firewall/bans/{id}/report", h(s.banReport))
	mux.Handle("GET /api/firewall/jails", h(s.banJails))
	mux.Handle("PUT /api/firewall/jails/{name}", h(s.banSetJail))
	mux.Handle("PUT /api/firewall/autoban", h(s.banSetEnabled))
}

func (s *server) banFail(w http.ResponseWriter, r *http.Request, err error) {
	var field *autoban.FieldError
	switch {
	case errors.As(err, &field):
		status := http.StatusBadRequest
		if field.Refused {
			status = http.StatusUnprocessableEntity
		}
		writeJSON(w, status, errorEnvelope{Error: errInvalidRule, Detail: field.Msg, Field: field.Field})
	case errors.Is(err, autoban.ErrNotFound):
		writeError(w, http.StatusNotFound, errNotFound, "no such ban")
	case errors.Is(err, autoban.ErrAlreadyBanned):
		writeError(w, http.StatusConflict, errConflict, "that address is already banned")
	case errors.Is(err, autoban.ErrNotActive):
		writeError(w, http.StatusConflict, errConflict, "that ban is no longer active; reload the page")
	case errors.Is(err, autoban.ErrNoAbuseKey):
		writeError(w, http.StatusConflict, errConflict, "set an AbuseIPDB API key in Settings first")
	case errors.Is(err, autoban.ErrNotReportable):
		writeError(w, http.StatusUnprocessableEntity, errInvalidRule, "only public addresses are reported")
	default:
		s.writeInternal(w, r, err)
	}
}

func (s *server) banList(b BanService, w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	before, _ := strconv.ParseInt(v.Get("before"), 10, 64)
	limit, _ := strconv.Atoi(v.Get("limit"))
	bans, err := b.List(r.Context(), autoban.ListQuery{
		History: v.Get("state") == "history", Jail: v.Get("jail"), Search: v.Get("q"), Before: before, Limit: limit,
	})
	if err != nil {
		s.banFail(w, r, err)
		return
	}
	if s.deps.Geo != nil {
		for i := range bans {
			if p, err := netip.ParsePrefix(bans[i].Addr); err == nil {
				bans[i].Country, _ = s.deps.Geo.Country(p.Addr())
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"bans": bans})
}

func (s *server) banSummary(b BanService, w http.ResponseWriter, r *http.Request) {
	sum, err := b.Summary(r.Context())
	if err != nil {
		s.banFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

// seconds converts a request's count without overflowing: an absurd value stays
// out of range rather than wrapping into it.
func seconds(n int64) time.Duration {
	const limit = int64(10 * 365 * 24 * 3600)
	return time.Duration(max(-1, min(n, limit))) * time.Second
}

func (s *server) banAdd(b BanService, w http.ResponseWriter, r *http.Request) {
	var in struct {
		Addr            string `json:"addr"`
		DurationSeconds int64  `json:"durationSeconds"`
		Permanent       bool   `json:"permanent"`
		Reason          string `json:"reason"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	out, err := b.Ban(r.Context(), autoban.ManualRequest{
		Addr: in.Addr, Duration: seconds(in.DurationSeconds), Permanent: in.Permanent, Reason: in.Reason,
	})
	if err != nil {
		s.banFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *server) banRemove(b BanService, w http.ResponseWriter, r *http.Request) {
	id, ok := fwID(w, r)
	if !ok {
		return
	}
	if err := b.Unban(r.Context(), id); err != nil {
		s.banFail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) banExtend(b BanService, w http.ResponseWriter, r *http.Request) {
	id, ok := fwID(w, r)
	if !ok {
		return
	}
	var in struct {
		DurationSeconds int64 `json:"durationSeconds"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	out, err := b.Extend(r.Context(), id, seconds(in.DurationSeconds))
	if err != nil {
		s.banFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) banPermanent(b BanService, w http.ResponseWriter, r *http.Request) {
	id, ok := fwID(w, r)
	if !ok || !fwEmptyBody(w, r) {
		return
	}
	out, err := b.MakePermanent(r.Context(), id)
	if err != nil {
		s.banFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) banReport(b BanService, w http.ResponseWriter, r *http.Request) {
	id, ok := fwID(w, r)
	if !ok || !fwEmptyBody(w, r) {
		return
	}
	if err := b.Report(r.Context(), id); err != nil {
		s.banFail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) banJails(b BanService, w http.ResponseWriter, r *http.Request) {
	jails, err := b.Jails(r.Context())
	if err != nil {
		s.banFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jails": jails})
}

func (s *server) banSetJail(b BanService, w http.ResponseWriter, r *http.Request) {
	var in autoban.Jail
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	in.Name = r.PathValue("name")
	out, err := b.SetJail(r.Context(), in)
	if err != nil {
		s.banFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// banSetEnabled turns automatic banning on or off. Turning it on where ipset is
// missing starts a job that installs it.
func (s *server) banSetEnabled(b BanService, w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	if err := b.SetEnabled(r.Context(), in.Enabled); err != nil {
		s.banFail(w, r, err)
		return
	}
	var job *jobs.Job
	if in.Enabled && s.deps.IPSet != nil && !s.deps.IPSet.Installed() && s.deps.Jobs != nil {
		j, err := s.deps.Jobs.Start(context.WithoutCancel(r.Context()), "ipset.install",
			func(ctx context.Context, out *jobs.Writer) error {
				_ = out.Line("Installing ipset")
				return s.deps.IPSet.Install(ctx)
			})
		if err != nil {
			s.writeInternal(w, r, err)
			return
		}
		job = &j
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": in.Enabled, "job": job})
}
