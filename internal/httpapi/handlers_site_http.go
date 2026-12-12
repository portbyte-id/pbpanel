package httpapi

import (
	"bytes"
	"io"
	"net/http"

	"github.com/portbyte-id/server-panel/internal/nginx"
	"github.com/portbyte-id/server-panel/internal/sites"
)

// redirectsResponse is a site's redirect rules.
type redirectsResponse struct {
	Redirects []nginx.Redirect `json:"redirects"`
}

// redirectsPutResponse is the rules after a save and the apply's warnings.
type redirectsPutResponse struct {
	Redirects []nginx.Redirect `json:"redirects"`
	applyResponse
}

// redirectsImportResponse reports an import: how many rows came in, and the rule
// count after it.
type redirectsImportResponse struct {
	Imported  int              `json:"imported"`
	Total     int              `json:"total"`
	Redirects []nginx.Redirect `json:"redirects"`
	applyResponse
}

// headersResponse is a site's headers and the places that cut them off.
type headersResponse struct {
	Headers     nginx.HeaderConfig `json:"headers"`
	Inheritance []string           `json:"inheritance"`
}

// headersPutResponse is the headers after a save, the apply's warnings, and the
// inheritance warnings of the site file as it now stands.
type headersPutResponse struct {
	Headers     nginx.HeaderConfig `json:"headers"`
	Inheritance []string           `json:"inheritance"`
	applyResponse
}

func nonNilRedirects(in []nginx.Redirect) []nginx.Redirect {
	if in == nil {
		return []nginx.Redirect{}
	}
	return in
}

func (s *server) handleGetSiteRedirects(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	rules, err := n.Sites.Redirects(r.Context(), r.PathValue("domain"))
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, redirectsResponse{Redirects: nonNilRedirects(rules)})
}

// handlePutSiteRedirects replaces the whole rule list. The rules are checked in
// full before anything is written, so a refusal names the row and changes nothing.
func (s *server) handlePutSiteRedirects(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	var req redirectsResponse
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	res, err := n.Sites.SetRedirects(r.Context(), r.PathValue("domain"), req.Redirects)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, redirectsPutResponse{Redirects: nonNilRedirects(res.Redirects), applyResponse: applyResponse{warningsOf(res.Apply)}})
}

// handleImportSiteRedirects reads CSV rules. mode=replace (the default) makes them
// the whole list; mode=append adds them after the rules the site has, and a source
// already listed as the same kind is refused. Either way a bad row refuses the
// whole file, with the line number, and nothing is applied.
func (s *server) handleImportSiteRedirects(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	mode := r.URL.Query().Get("mode")
	if mode == "" {
		mode = "replace"
	}
	if mode != "replace" && mode != "append" {
		writeJSON(w, http.StatusUnprocessableEntity, errorEnvelope{Error: errInvalidInput, Detail: "mode must be replace or append", Field: "mode"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, nginx.MaxRedirectsCSV+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, "the CSV could not be read")
		return
	}
	if len(body) > nginx.MaxRedirectsCSV {
		writeJSON(w, http.StatusRequestEntityTooLarge, errorEnvelope{Error: errInvalidInput, Detail: "the CSV is larger than the limit; split it", Field: "csv"})
		return
	}
	parsed, lines, err := nginx.ParseRedirectsCSV(bytes.NewReader(body))
	if err != nil {
		s.writeCSVError(w, err)
		return
	}
	if _, err := nginx.CheckRedirects(parsed); err != nil {
		s.writeCSVError(w, nginx.LineError(err, lines))
		return
	}
	domain := r.PathValue("domain")
	combined := parsed
	if mode == "append" {
		existing, err := n.Sites.Redirects(r.Context(), domain)
		if err != nil {
			s.writeNginxError(w, r, err)
			return
		}
		taken := make(map[string]bool, len(existing))
		for _, e := range existing {
			taken[string(e.Kind)+"\x00"+e.Source] = true
		}
		for i, p := range parsed {
			if taken[string(p.Kind)+"\x00"+p.Source] {
				s.writeCSVError(w, &nginx.CheckError{Row: lines[i], Field: "source", Msg: p.Source + " already has a " + string(p.Kind) + " rule"})
				return
			}
		}
		combined = append(append([]nginx.Redirect{}, existing...), parsed...)
	}
	res, err := n.Sites.SetRedirects(r.Context(), domain, combined)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, redirectsImportResponse{
		Imported: len(parsed), Total: len(res.Redirects), Redirects: nonNilRedirects(res.Redirects),
		applyResponse: applyResponse{warningsOf(res.Apply)},
	})
}

// writeCSVError answers an input error of the CSV or of the rule list with the
// same 422 envelope the other inputs use.
func (s *server) writeCSVError(w http.ResponseWriter, err error) {
	if ce, ok := nginx.AsCheckError(err); ok {
		writeJSON(w, http.StatusUnprocessableEntity, errorEnvelope{Error: errInvalidInput, Detail: ce.Error(), Field: ce.Field})
		return
	}
	writeError(w, http.StatusInternalServerError, errInternal, "the CSV could not be checked")
}

// handleExportSiteRedirects writes the rules as CSV, in the order nginx tries them.
func (s *server) handleExportSiteRedirects(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	rules, err := n.Sites.Redirects(r.Context(), domain)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	var buf bytes.Buffer
	if err := nginx.WriteRedirectsCSV(&buf, rules); err != nil {
		s.writeInternal(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+domain+`-redirects.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// nonNilHeaders returns a header set whose lists are arrays, never null: the SPA
// reads their length. A set with no saved row has no custom headers and no origins.
func nonNilHeaders(h nginx.HeaderConfig) nginx.HeaderConfig {
	if h.Custom == nil {
		h.Custom = []nginx.CustomHeader{}
	}
	if h.CORS.Origins == nil {
		h.CORS.Origins = []string{}
	}
	return h
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func (s *server) handleGetSiteHeaders(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	h, err := n.Sites.Headers(r.Context(), domain)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	warn, err := n.Sites.SiteWarnings(r.Context(), domain)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, headersResponse{Headers: nonNilHeaders(h), Inheritance: nonNilStrings(warn)})
}

// handlePutSiteHeaders replaces the site's headers and alias redirect.
func (s *server) handlePutSiteHeaders(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	var req nginx.HeaderConfig
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	domain := r.PathValue("domain")
	res, err := n.Sites.SetHeaders(r.Context(), domain, req)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	warn, err := n.Sites.SiteWarnings(r.Context(), domain)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, headersPutResponse{Headers: nonNilHeaders(res.Headers), Inheritance: nonNilStrings(warn), applyResponse: applyResponse{warningsOf(res.Apply)}})
}

// handleSiteHTTPCheck requests the site through the panel and reports the chain.
func (s *server) handleSiteHTTPCheck(n *NginxDeps, w http.ResponseWriter, r *http.Request) {
	var req sites.CheckRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest, decodeErrorDetail(err))
		return
	}
	res, err := n.Sites.HTTPCheck(r.Context(), r.PathValue("domain"), req)
	if err != nil {
		s.writeNginxError(w, r, err)
		return
	}
	if res.Chain == nil {
		res.Chain = []sites.CheckHop{}
	}
	if res.Headers == nil {
		res.Headers = []sites.CheckHeader{}
	}
	writeJSON(w, http.StatusOK, res)
}
