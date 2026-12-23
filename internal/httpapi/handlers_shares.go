package httpapi

import (
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/portbyte-id/server-panel/internal/fm"
)

// sharePrefix is where public file links live.
const sharePrefix = "/s/"

// logPath is the request path as it may be logged: a share link's token is a
// credential, so it never reaches the log.
func logPath(r *http.Request) string {
	if strings.HasPrefix(r.URL.Path, sharePrefix) {
		return sharePrefix + "[redacted]"
	}
	return r.URL.Path
}

func (s *server) fmShareList(f FileManager, w http.ResponseWriter, r *http.Request) {
	shares, err := f.ListShares(r.Context())
	if err != nil {
		s.writeInternal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Shares []fm.Share `json:"shares"`
	}{shares})
}

func (s *server) fmShareCreate(f FileManager, w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
		// ExpiresIn is the link's life in seconds; 0 never expires.
		ExpiresIn int64 `json:"expires_in"`
	}
	if !s.fmBody(w, r, &body) {
		return
	}
	clean, ok := s.fmPath(f, w, r, body.Path)
	if !ok {
		return
	}
	// Checked in seconds: a huge count would wrap around as a Duration.
	if body.ExpiresIn < 0 || body.ExpiresIn > int64(fm.MaxShareTTL/time.Second) {
		writeError(w, http.StatusBadRequest, errInvalidInput, "expires_in must be between 0 and 366 days, in seconds")
		return
	}
	noteTarget(r, clean)
	note(r, "expires_in", body.ExpiresIn)
	share, err := f.CreateShare(r.Context(), clean, time.Duration(body.ExpiresIn)*time.Second)
	if err != nil {
		s.writeFMError(w, r, err)
		return
	}
	note(r, "share_id", share.ID)
	writeJSON(w, http.StatusCreated, share)
}

func (s *server) fmShareRevoke(f FileManager, w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	note(r, "share_id", id)
	target, err := f.RevokeShare(r.Context(), id)
	if err != nil {
		s.writeFMError(w, r, err)
		return
	}
	noteTarget(r, target)
	w.WriteHeader(http.StatusNoContent)
}

// handleShareDownload serves the file behind a public link to anyone who has it.
// Every refusal is the same plain 404.
func (s *server) handleShareDownload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	unavailable := func() {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "This link is not available.\n")
	}
	if s.deps.Files == nil {
		unavailable()
		return
	}
	file, info, share, err := s.deps.Files.OpenShare(r.Context(), r.PathValue("token"))
	if err != nil {
		if !errors.Is(err, fm.ErrNotFound) {
			s.logger.ErrorContext(r.Context(), "share download failed", "error", err, "request_id", requestIDFrom(r.Context()))
		}
		unavailable()
		return
	}
	defer func() { _ = file.Close() }()
	// A resumed download asks for a later range and is not a second download.
	rng := r.Header.Get("Range")
	if r.Method == http.MethodGet && (rng == "" || strings.HasPrefix(rng, "bytes=0-")) {
		if err := s.deps.Files.RecordShareDownload(r.Context(), share.ID); err != nil {
			s.logger.WarnContext(r.Context(), "share download not counted", "error", err, "share_id", share.ID)
		}
	}
	name := path.Base(share.Path)
	// As for a signed-in download: never rendered in the panel's origin.
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", contentDisposition(name))
	http.ServeContent(w, r, name, info.ModTime(), file)
}
