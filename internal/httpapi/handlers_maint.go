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
