package httpapi

import (
	"net/http"
	"net/netip"

	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/sites"
)

// errSharedHost refuses a login on a name a hosted app also answers to.
const errSharedHost = "shared_host"

// siteSharesHost reports whether the panel was opened on the name of a hosted site
// that runs code. Cookies ignore the port, so a session opened on
// example.com:8443 is also sent to the site on example.com:443, and whoever
// controls that site's code then controls the panel. No session may exist there.
//
// A static site never sees a cookie, so it may share the panel's name: that is how
// the panel gets its own certificate over HTTP-01.
func (s *server) siteSharesHost(r *http.Request) (bool, error) {
	if fromThisHost(r) {
		return false, nil
	}
	return sites.RunsCodeOn(r.Context(), s.deps.Store.DB(), requestHostName(r.Host))
}

// fromThisHost reports whether the request came over loopback: an SSH tunnel, or a
// site the operator set up as a proxy in front of the panel. Such a site carries
// the session on purpose, so the shared-name rules do not apply to it.
func fromThisHost(r *http.Request) bool {
	ip, err := netip.ParseAddr(clientIP(r))
	return err == nil && ip.Unmap().IsLoopback()
}

// sharedHostDetail tells the operator how to reach the panel instead.
func (s *server) sharedHostDetail(r *http.Request) string {
	msg := requestHostName(r.Host) + " is also a PHP or proxy site on this server, and that site would receive your panel session. " +
		"Open the panel at the server's IP address or another name instead."
	if bound, err := s.deps.Settings.Str(r.Context(), settings.KeyPanelDomain); err == nil && bound != "" {
		msg += " The panel is bound to this name, so first run `pbp domain-binding remove` on the server."
	}
	return msg
}

// checkSiteNames refuses to give a site that runs code the name the panel is open
// at, which would end the operator's own session. A name such a site already has
// is let through, so its other settings stay editable. A name that does not
// normalize is left to the site manager, for its own message.
func (s *server) checkSiteNames(r *http.Request, domain string, aliases []string) error {
	if fromThisHost(r) {
		return nil
	}
	host := requestHostName(r.Host)
	field := "domain"
	for _, raw := range append([]string{domain}, aliases...) {
		if name, err := sites.NormalizeDomain(field, raw); err == nil && name == host {
			taken, err := sites.RunsCodeOn(r.Context(), s.deps.Store.DB(), host)
			if err != nil || taken {
				return err
			}
			return &sites.ValidationError{Field: field, Msg: "you opened the panel at " + host +
				", and a PHP or proxy site with that name would receive your panel session. " +
				"Open the panel at the server's IP address or another name first."}
		}
		field = "aliases"
	}
	return nil
}
