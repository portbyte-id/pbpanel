package httpapi

import (
	"net/http"

	"github.com/portbyte-id/server-panel/internal/version"
)

// healthResponse is what GET /api/health answers.
type healthResponse struct {
	Status  string `json:"status"`
	Version string `json:"version,omitempty"`
}

// handleHealth reports that this binary is serving.
//
// It stays the cheapest handler in the panel: no session, no database read, no
// file. `panel upgrade` polls it to decide whether a new binary came up, so a
// database read would make that decision depend on the database being free.
//
// The version is for this host only: it tells a stranger which known bugs to try.
func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	resp := healthResponse{Status: "ok"}
	if fromThisHost(r) {
		resp.Version = version.Version
	}
	writeJSON(w, http.StatusOK, resp)
}
