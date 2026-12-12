package nginx

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The HTTP/3 status is what the panel can say without a QUIC client. It asks each
// HTTPS site, over TCP on loopback and with the site's name, whether the answer
// names h3 in Alt-Svc, and it reads the kernel's UDP table for a socket on port
// 443. Neither proves that a browser on the internet reaches the site: UDP 443 can
// be blocked upstream, and only a QUIC client outside the host shows that. The
// status says so in Note.

// http3ProbeAddr is where nginx answers HTTPS on this host.
const http3ProbeAddr = "127.0.0.1:443"

// http3ProbeTimeout bounds one probe, handshake included.
const http3ProbeTimeout = 3 * time.Second

// http3ProbeWorkers is how many sites are probed at once.
const http3ProbeWorkers = 8

// http3Note is the limit of the check, shown with every status.
const http3Note = "Checked on this host only: a TCP probe to 127.0.0.1:443 for each site with a certificate, and the kernel's UDP 443 table. It shows what nginx sends, not what a browser on the internet receives; UDP 443 can be blocked upstream."

// HTTP3Site is one site's row of the status.
type HTTP3Site struct {
	Domain      string `json:"domain"`
	Certificate bool   `json:"certificate"`
	// AltSvc is the Alt-Svc header the site answered with, "" when none.
	AltSvc string `json:"alt_svc"`
	// Error says why the probe failed; empty when it answered.
	Error string `json:"error,omitempty"`
}

// HTTP3Status is the whole answer of GET /api/nginx/http3.
type HTTP3Status struct {
	Enabled bool `json:"enabled"`
	// UDP443 is "listening" when a UDP socket is bound to port 443, "closed" when
	// none is, and "unknown" when the kernel table cannot be read.
	UDP443 string      `json:"udp_443"`
	Sites  []HTTP3Site `json:"sites"`
	Note   string      `json:"note"`
}

// CheckHTTP3 fills in the status for sites: each site with a certificate is
// probed for its Alt-Svc header, a few at a time. A site without one has no probe
// and no Alt-Svc.
func CheckHTTP3(ctx context.Context, enabled bool, sites []HTTP3Site) HTTP3Status {
	out := HTTP3Status{Enabled: enabled, UDP443: UDP443State(), Sites: append([]HTTP3Site(nil), sites...), Note: http3Note}
	sem := make(chan struct{}, http3ProbeWorkers)
	var wg sync.WaitGroup
	for i := range out.Sites {
		if !out.Sites[i].Certificate {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(s *HTTP3Site) {
			defer wg.Done()
			defer func() { <-sem }()
			alt, err := ProbeAltSvc(ctx, http3ProbeAddr, s.Domain)
			s.AltSvc = alt
			if err != nil {
				s.Error = err.Error()
			}
		}(&out.Sites[i])
	}
	wg.Wait()
	return out
}

// ProbeAltSvc connects to addr over TCP with domain as the TLS name and the Host
// header, asks for the root with HEAD, and returns the response's Alt-Svc header.
//
// The certificate is not verified. The probe reads one header from the panel's own
// loopback listener, and whether the certificate is good is a question for the TLS
// section, not for this read. The domain is checked first: it goes into the request
// as is, so a value that could end the header line is refused.
func ProbeAltSvc(ctx context.Context, addr, domain string) (string, error) {
	if err := safeToken("domain", domain); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, http3ProbeTimeout)
	defer cancel()
	var d net.Dialer
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", err
	}
	defer func() { _ = raw.Close() }()
	_ = raw.SetDeadline(time.Now().Add(http3ProbeTimeout))
	conn := tls.Client(raw, &tls.Config{
		ServerName:         domain,
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // see the comment above: only a header is read
	})
	if err := conn.HandshakeContext(ctx); err != nil {
		return "", fmt.Errorf("TLS handshake: %w", err)
	}
	req := "HEAD / HTTP/1.1\r\nHost: " + domain + "\r\nConnection: close\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		return "", err
	}
	resp, err := http.ReadResponse(bufio.NewReader(io.LimitReader(conn, 64<<10)), &http.Request{Method: http.MethodHead})
	if err != nil {
		return "", fmt.Errorf("read response: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.Header.Get("Alt-Svc"), nil
}

// UDP443State reads the kernel's UDP tables for a socket bound to port 443.
func UDP443State() string {
	return udp443StateFrom([]string{"/proc/net/udp", "/proc/net/udp6"})
}

// udp443StateFrom is UDP443State over the given table files; a file that cannot
// be read is skipped, and when none can be read the state is unknown.
func udp443StateFrom(files []string) string {
	read := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		read++
		if udpBoundTo(b, 443) {
			return "listening"
		}
	}
	if read == 0 {
		return "unknown"
	}
	return "closed"
}

// udpBoundTo reports whether a /proc/net/udp table has a socket whose local port is
// port. A row's second field is the local address, `address:port` in hex; the
// header row has no colon there and is skipped by the parse.
func udpBoundTo(table []byte, port uint64) bool {
	for _, line := range strings.Split(string(table), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		i := strings.LastIndexByte(f[1], ':')
		if i < 0 {
			continue
		}
		if p, err := strconv.ParseUint(f[1][i+1:], 16, 16); err == nil && p == port {
			return true
		}
	}
	return false
}
