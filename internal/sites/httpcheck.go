package sites

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/portbyte-id/server-panel/internal/nginx"
)

// CheckRequest is one request the check makes through the panel.
type CheckRequest struct {
	Path     string `json:"path"`
	ViaHTTPS bool   `json:"via_https"`
}

// CheckHop is one response in the chain.
type CheckHop struct {
	URL      string `json:"url"`
	Status   int    `json:"status"`
	Location string `json:"location,omitempty"`
	// NotFollowed is set on a redirect to another host: it is reported, not followed.
	NotFollowed bool `json:"not_followed,omitempty"`
}

// CheckHeader is one response header of the last response.
type CheckHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// CheckResult is what the check saw: each redirect in order, then the headers of
// the last response, and why the chain stopped when it did not reach a response
// that is not a redirect.
type CheckResult struct {
	Chain   []CheckHop    `json:"chain"`
	Headers []CheckHeader `json:"headers"`
	// Stopped is "" for a final response, else "loop", "limit", "other_host" or
	// "unreachable".
	Stopped string `json:"stopped"`
	Detail  string `json:"detail,omitempty"`
}

// maxCheckHops bounds how many redirects the check follows.
const maxCheckHops = 10

// checkTimeout bounds the whole check.
const checkTimeout = 5 * time.Second

// checkPorts are the loopback ports the check dials. They are variables so a test
// can point them at its own listener; nothing else changes them.
var checkPorts = struct{ HTTP, HTTPS string }{HTTP: "80", HTTPS: "443"}

// HTTPCheck requests a site through the panel's own nginx on loopback and reports the
// redirect chain and the final headers. The connection goes to 127.0.0.1 with the
// site's name in the Host header and SNI, so it exercises the rules the way a
// visitor's request does. Only loopback is dialled, and redirects are followed
// only while they stay on the site's own host.
func (m *Manager) HTTPCheck(ctx context.Context, domain string, req CheckRequest) (CheckResult, error) {
	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return CheckResult{}, err
	}
	p := strings.TrimSpace(req.Path)
	if p == "" {
		p = "/"
	}
	if !strings.HasPrefix(p, "/") || len(p) > 2048 || strings.ContainsAny(p, " \t\r\n") {
		return CheckResult{}, invalid("path", "must be an absolute path with no spaces")
	}
	scheme := "http"
	if req.ViaHTTPS {
		scheme = "https"
	}
	start := scheme + "://" + s.Domain + p

	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	client := &http.Client{
		Timeout: checkTimeout,
		Transport: &http.Transport{
			DialContext:       loopbackDial,
			DisableKeepAlives: true,
			Proxy:             nil,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()

	var out CheckResult
	cur := start
	seen := map[string]bool{}
	for hop := 0; ; hop++ {
		if hop == maxCheckHops {
			out.Stopped = "limit"
			return out, nil
		}
		hr, err := http.NewRequestWithContext(ctx, http.MethodGet, cur, nil)
		if err != nil {
			return CheckResult{}, invalid("path", "%v", err)
		}
		hr.Header.Set("User-Agent", "pb-panel-check")
		resp, err := client.Do(hr)
		if err != nil {
			out.Stopped = "unreachable"
			out.Detail = err.Error()
			return out, nil
		}
		_ = resp.Body.Close()
		h := CheckHop{URL: cur, Status: resp.StatusCode}
		loc := resp.Header.Get("Location")
		if resp.StatusCode < 300 || resp.StatusCode > 399 || loc == "" {
			out.Chain = append(out.Chain, h)
			out.Headers = sortedHeaders(resp.Header)
			return out, nil
		}
		next, err := hr.URL.Parse(loc)
		if err != nil {
			out.Chain = append(out.Chain, h)
			out.Stopped, out.Detail = "unreachable", "the Location header is not a URL: "+loc
			return out, nil
		}
		h.Location = next.String()
		if !strings.EqualFold(next.Hostname(), s.Domain) {
			h.NotFollowed = true
			out.Chain = append(out.Chain, h)
			out.Stopped = "other_host"
			return out, nil
		}
		out.Chain = append(out.Chain, h)
		if seen[cur] || cur == next.String() {
			out.Stopped = "loop"
			return out, nil
		}
		seen[cur] = true
		cur = next.String()
	}
}

// loopbackDial connects to the loopback address of the port the request names,
// and to nothing else: whatever host the URL carries, the connection stays on
// this machine.
func loopbackDial(ctx context.Context, _, addr string) (net.Conn, error) {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var target string
	switch port {
	case "80":
		target = checkPorts.HTTP
	case "443":
		target = checkPorts.HTTPS
	default:
		return nil, fmt.Errorf("sites: the check only reaches the site's own ports, not %s", port)
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", target))
}

func sortedHeaders(h http.Header) []CheckHeader {
	out := make([]CheckHeader, 0, len(h))
	for name, values := range h {
		out = append(out, CheckHeader{Name: name, Value: strings.Join(values, ", ")})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// SiteWarnings are the places in a site's file that cut its headers off: a location
// that sets its own add_header (see nginx.InheritanceWarnings). A site file that
// does not exist has none.
func (m *Manager) SiteWarnings(ctx context.Context, domain string) ([]string, error) {
	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return nil, err
	}
	content, err := m.fs.ReadFile(m.p.SiteFile(s.Domain))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("sites: read %s: %w", m.p.SiteFile(s.Domain), err)
	}
	w := nginx.InheritanceWarnings(content)
	if w == nil {
		w = []string{}
	}
	return w, nil
}
