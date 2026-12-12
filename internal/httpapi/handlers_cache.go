package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/portbyte-id/server-panel/internal/cache"
	"github.com/portbyte-id/server-panel/internal/jobs"
	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/sites"
)

// cacheResponse is a site's cache settings and the size its zones take on disk.
type cacheResponse struct {
	Cache     cache.Config `json:"cache"`
	SizeBytes int64        `json:"size_bytes"`
	// Hits and Misses cover the last hour, from the site metrics.
	Hits   int64 `json:"hits"`
	Misses int64 `json:"misses"`
}

// cacheCounter is the part of the metrics service the cache page reads.
type cacheCounter interface {
	CacheCounts(ctx context.Context, domain string, window time.Duration) (hits, misses int64, err error)
}

// cachePutResponse is the settings after a save and the apply's warnings.
type cachePutResponse struct {
	Cache cache.Config `json:"cache"`
	applyResponse
}

// cachePurgeRequest is what the purge form sends: the scope, and the URL or the
// prefix it applies to (empty for a whole-site purge).
type cachePurgeRequest struct {
	Scope string `json:"scope"`
	Value string `json:"value"`
}

// cachePurgeResponse carries the job a purge started. The job's lines report the
// progress of a prefix purge and the count it removed.
type cachePurgeResponse struct {
	Job *jobs.Job `json:"job"`
}

func (s *server) handleGetSiteCache(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	c, err := n.Sites.Cache(r.Context(), domain)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	size, err := n.Sites.CacheBytes(r.Context(), domain)
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	res := cacheResponse{Cache: c, SizeBytes: size}
	// Without the metrics history the ratio is simply not known.
	if m, ok := s.deps.Metrics.(cacheCounter); ok {
		if res.Hits, res.Misses, err = m.CacheCounts(r.Context(), domain, time.Hour); err != nil {
			s.writeInternal(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, res)
}

// handlePutSiteCache saves a site's cache settings. A size or zone the body leaves
// out takes the panel's default setting, and the value it takes is stored with
// the site, so a later change to the default does not move this site.
func (s *server) handlePutSiteCache(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	var in cache.Config
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	ctx := r.Context()
	if in.MaxSizeMB == 0 {
		raw, err := s.deps.Settings.Str(ctx, settings.KeyCacheDefaultMaxSize)
		if err != nil {
			s.writeInternal(w, r, err)
			return
		}
		mb, err := cache.ParseSizeMB(raw)
		if err != nil {
			s.writeInternal(w, r, err)
			return
		}
		in.MaxSizeMB = mb
	}
	if in.ZoneMB == 0 {
		zone, err := s.deps.Settings.Int(ctx, settings.KeyCacheZoneMB)
		if err != nil {
			s.writeInternal(w, r, err)
			return
		}
		in.ZoneMB = zone
	}
	note(r, "action", "cache.set")
	res, err := n.Sites.SetCache(ctx, r.PathValue("domain"), in)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, cachePutResponse{Cache: res.Cache, applyResponse: applyResponse{warningsOf(res.Apply)}})
}

// handlePurgeSiteCache starts a purge of one site as a job. The request is checked
// before the job starts, so a bad scope or path is refused with nothing queued.
func (s *server) handlePurgeSiteCache(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	var req cachePurgeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	scope := sites.PurgeScope(req.Scope)
	if err := sites.CheckPurge(scope, req.Value); err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	domain := r.PathValue("domain")
	if _, err := n.Sites.Get(r.Context(), domain); err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	note(r, "action", "cache.purge")
	job, err := s.deps.Jobs.Start(context.WithoutCancel(r.Context()), "cache.purge", func(ctx context.Context, out *jobs.Writer) error {
		removed, err := n.Sites.PurgeCache(ctx, domain, scope, req.Value, func(read int) {
			_ = out.Printf("read %d cache files", read)
		})
		if err != nil {
			return err
		}
		if scope == sites.PurgeScopeSite {
			_ = out.Line("the site's cache is empty")
		} else {
			_ = out.Printf("removed %d cached responses", removed)
		}
		return nil
	})
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, cachePurgeResponse{Job: &job})
}

// handlePurgeAllCache empties the cache of every site as one job.
func (s *server) handlePurgeAllCache(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	note(r, "action", "cache.purge_all")
	job, err := s.deps.Jobs.Start(context.WithoutCancel(r.Context()), "cache.purge_all", func(ctx context.Context, out *jobs.Writer) error {
		count, err := n.Sites.PurgeAllCache(ctx)
		if err != nil {
			return err
		}
		_ = out.Printf("emptied the cache of %d sites", count)
		return nil
	})
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, cachePurgeResponse{Job: &job})
}
