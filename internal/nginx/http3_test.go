package nginx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A /proc/net/udp table with a header, a socket on 443 and one on 53.
const udpTableWith443 = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode ref pointer drops
   0: 00000000:01BB 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 1234 2 0000000000000000 0
   1: 0100007F:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 5678 2 0000000000000000 0
`

const udpTableWithout443 = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode ref pointer drops
   0: 0100007F:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 5678 2 0000000000000000 0
`

func TestUDPBoundToFindsPort443Only(t *testing.T) {
	if !udpBoundTo([]byte(udpTableWith443), 443) {
		t.Error("port 443 not found in a table that binds it")
	}
	if udpBoundTo([]byte(udpTableWithout443), 443) {
		t.Error("port 443 reported in a table that does not bind it")
	}
	if udpBoundTo([]byte(""), 443) {
		t.Error("an empty table reports port 443")
	}
}

func TestUDP443StateReadsTablesAndReportsUnknownWhenNone(t *testing.T) {
	dir := t.TempDir()
	with := filepath.Join(dir, "with")
	without := filepath.Join(dir, "without")
	if err := os.WriteFile(with, []byte(udpTableWith443), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(without, []byte(udpTableWithout443), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := udp443StateFrom([]string{without}); got != "closed" {
		t.Errorf("table without 443 = %q, want closed", got)
	}
	if got := udp443StateFrom([]string{without, with}); got != "listening" {
		t.Errorf("table with 443 = %q, want listening", got)
	}
	if got := udp443StateFrom([]string{filepath.Join(dir, "missing")}); got != "unknown" {
		t.Errorf("no readable table = %q, want unknown", got)
	}
}

// A TLS server that answers HEAD with an Alt-Svc header, standing in for nginx on
// 443: the probe must read that header back over a real handshake.
func TestProbeAltSvcReadsTheHeader(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Alt-Svc", `h3=":443"; ma=86400`)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "https://")
	got, err := ProbeAltSvc(context.Background(), addr, "a.test")
	if err != nil {
		t.Fatalf("ProbeAltSvc: %v", err)
	}
	if got != `h3=":443"; ma=86400` {
		t.Errorf("Alt-Svc = %q", got)
	}
}

func TestProbeAltSvcRefusesADomainThatCouldBreakTheRequest(t *testing.T) {
	if _, err := ProbeAltSvc(context.Background(), "127.0.0.1:1", "a.test\r\nX: y"); err == nil {
		t.Error("a domain with a line break was probed")
	}
}

// A site without a certificate is not probed: it has no HTTPS to ask, and its
// row carries no Alt-Svc and no error.
func TestCheckHTTP3LeavesSitesWithoutCertificatesAlone(t *testing.T) {
	st := CheckHTTP3(context.Background(), true, []HTTP3Site{{Domain: "plain.test"}})
	if !st.Enabled || len(st.Sites) != 1 {
		t.Fatalf("status = %+v", st)
	}
	row := st.Sites[0]
	if row.AltSvc != "" || row.Error != "" {
		t.Errorf("a site without a certificate was probed: %+v", row)
	}
	if st.Note == "" {
		t.Error("the status carries no note about its limit")
	}
}
