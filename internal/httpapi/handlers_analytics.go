package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/portbyte-id/server-panel/internal/analytics"
	"github.com/portbyte-id/server-panel/internal/jobs"
	"github.com/portbyte-id/server-panel/internal/wafmon"
)

// AnalyticsService is the part of the traffic analytics the routes use; tests
// substitute a fake. A nil AnalyticsService leaves every /api/analytics route
// answering 503.
type AnalyticsService interface {
	Summary(ctx context.Context, domain, from, to string, bots bool) (analytics.Summary, error)
	Series(ctx context.Context, domain, from, to, step string, bots bool) ([]analytics.Point, error)
	Top(ctx context.Context, domain, dim, from, to string, limit int) ([]analytics.TopRow, error)
	ExportCSV(ctx context.Context, domain, from, to string, w io.Writer) error
	Config(domain string) analytics.Config
	SetConfig(ctx context.Context, domain string, c analytics.Config) error
	Backfill(ctx context.Context, domain string, progress func(done, total int)) (analytics.BackfillResult, error)
}

// analyticsDefaultDays is the range a request without from and to gets.
const analyticsDefaultDays = 30

func (s *server) analyticsRoutes(mux *http.ServeMux) {
	h := func(fn func(AnalyticsService, http.ResponseWriter, *http.Request)) http.Handler {
		return s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a := s.deps.Analytics
			if a == nil {
				writeError(w, http.StatusServiceUnavailable, errUnavailable,
					"traffic analytics is not available; see the daemon log")
				return
			}
			fn(a, w, r)
		}))
	}
	mux.Handle("GET /api/analytics/sites/{domain}/summary", h(s.analyticsSummary))
	mux.Handle("GET /api/analytics/sites/{domain}/series", h(s.analyticsSeries))
	mux.Handle("GET /api/analytics/sites/{domain}/top", h(s.analyticsTop))
	mux.Handle("GET /api/analytics/sites/{domain}/export.csv", h(s.analyticsExport))
	mux.Handle("GET /api/analytics/sites/{domain}/settings", h(s.analyticsGetSettings))
	mux.Handle("PUT /api/analytics/sites/{domain}/settings", h(s.analyticsPutSettings))
	mux.Handle("POST /api/analytics/sites/{domain}/backfill", h(s.analyticsBackfill))
}

// analyticsDomain reads and validates the site in the path.
func analyticsDomain(w http.ResponseWriter, r *http.Request) (string, bool) {
	d := r.PathValue("domain")
	if !wafmon.ValidDomain(d) {
		writeError(w, http.StatusBadRequest, errBadRequest, "not a valid site domain")
		return "", false
	}
	return d, true
}

// analyticsRange reads from and to (YYYY-MM-DD, panel zone). Without them the last
// thirty days are used.
func analyticsRange(r *http.Request) (string, string) {
	q := r.URL.Query()
	from, to := strings.TrimSpace(q.Get("from")), strings.TrimSpace(q.Get("to"))
	if from == "" || to == "" {
		now := time.Now()
		to = now.Format("2006-01-02")
		from = now.AddDate(0, 0, -(analyticsDefaultDays - 1)).Format("2006-01-02")
	}
	return from, to
}

func analyticsBoolQuery(r *http.Request, key string) bool {
	v := strings.TrimSpace(r.URL.Query().Get(key))
	return v == "1" || strings.EqualFold(v, "true")
}

// analyticsError maps the service's errors: a bad range or dimension is the
// caller's, anything else is the daemon's.
func (s *server) analyticsError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, analytics.ErrBadRange) || errors.Is(err, analytics.ErrBadDimension) {
		writeError(w, http.StatusBadRequest, errBadRequest, err.Error())
		return
	}
	s.writeInternal(w, r, err)
}

func (s *server) analyticsSummary(a AnalyticsService, w http.ResponseWriter, r *http.Request) {
	domain, ok := analyticsDomain(w, r)
	if !ok {
		return
	}
	from, to := analyticsRange(r)
	sum, err := a.Summary(r.Context(), domain, from, to, analyticsBoolQuery(r, "bots"))
	if err != nil {
		s.analyticsError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

func (s *server) analyticsSeries(a AnalyticsService, w http.ResponseWriter, r *http.Request) {
	domain, ok := analyticsDomain(w, r)
	if !ok {
		return
	}
	from, to := analyticsRange(r)
	step := "day"
	if r.URL.Query().Get("step") == "hour" {
		step = "hour"
	}
	points, err := a.Series(r.Context(), domain, from, to, step, analyticsBoolQuery(r, "bots"))
	if err != nil {
		s.analyticsError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"step": step, "points": points})
}

func (s *server) analyticsTop(a AnalyticsService, w http.ResponseWriter, r *http.Request) {
	domain, ok := analyticsDomain(w, r)
	if !ok {
		return
	}
	from, to := analyticsRange(r)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	dim := r.URL.Query().Get("dim")
	rows, err := a.Top(r.Context(), domain, dim, from, to, limit)
	if err != nil {
		s.analyticsError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dim": dim, "rows": rows})
}

func (s *server) analyticsExport(a AnalyticsService, w http.ResponseWriter, r *http.Request) {
	domain, ok := analyticsDomain(w, r)
	if !ok {
		return
	}
	from, to := analyticsRange(r)
	// Checking the range first makes a bad one a 400 rather than a cut-off file.
	if _, err := a.Summary(r.Context(), domain, from, to, false); err != nil {
		s.analyticsError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="analytics-%s-%s-%s.csv"`, domain, from, to))
	// Once the header is out a failure cannot change the status; the client sees a
	// short file.
	_ = a.ExportCSV(r.Context(), domain, from, to, w)
}

func (s *server) analyticsGetSettings(a AnalyticsService, w http.ResponseWriter, r *http.Request) {
	domain, ok := analyticsDomain(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, a.Config(domain))
}

func (s *server) analyticsPutSettings(a AnalyticsService, w http.ResponseWriter, r *http.Request) {
	domain, ok := analyticsDomain(w, r)
	if !ok {
		return
	}
	var c analytics.Config
	if err := decodeJSON(w, r, &c); err != nil {
		return
	}
	if err := a.SetConfig(r.Context(), domain, c); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, a.Config(domain))
}

// analyticsBackfill starts the "Import history from logs" job for a site.
func (s *server) analyticsBackfill(a AnalyticsService, w http.ResponseWriter, r *http.Request) {
	domain, ok := analyticsDomain(w, r)
	if !ok {
		return
	}
	note(r, "action", "analytics.backfill")
	job, err := s.deps.Jobs.Start(context.WithoutCancel(r.Context()), "analytics.backfill", func(ctx context.Context, out *jobs.Writer) error {
		res, err := a.Backfill(ctx, domain, func(done, total int) {
			_ = out.Line(fmt.Sprintf("read %d of %d logs", done, total))
		})
		if err != nil {
			return err
		}
		_ = out.Line(fmt.Sprintf("wrote %d days from %d lines (%d days already had rows)", res.Days, res.Lines, res.Skipped))
		return nil
	})
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}
