package httpapi

import (
	"net/http"

	"github.com/portbyte-id/server-panel/internal/sites"
)

// handleGetSiteMaint returns a site's maintenance state: the switch, the allow-list,
// the open paths, the page and the current bypass link.
func (s *server) handleGetSiteMaint(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	st, err := n.Sites.Maint(r.Context(), r.PathValue("domain"))
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handlePutSiteMaint changes a site's maintenance. The change goes through confedit,
// so `nginx -t` runs before nginx reloads; a rejection leaves the old files and
// settings in place.
func (s *server) handlePutSiteMaint(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	var req sites.MaintInput
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	st, err := n.Sites.SetMaint(r.Context(), r.PathValue("domain"), req)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// bulkMaintRequest is the body of the bulk switch: the sites, and whether
// maintenance goes on or off for all of them.
type bulkMaintRequest struct {
	Domains []string `json:"domains"`
	Active  bool     `json:"active"`
}

// handleBulkSiteMaint switches maintenance on or off for many sites in one change:
// one nginx test and one reload. If any site cannot take the change, none does.
func (s *server) handleBulkSiteMaint(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	var req bulkMaintRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	st, err := n.Sites.SetMaintMany(r.Context(), req.Domains, req.Active)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	if st == nil {
		st = []sites.MaintState{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sites": st})
}

// handleSiteMaintSummary returns the sites that are in maintenance or have a window
// waiting, with what they are: the sites list shows them as chips.
func (s *server) handleSiteMaintSummary(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	eff, err := n.Sites.MaintSummary(r.Context())
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"effective": eff})
}
