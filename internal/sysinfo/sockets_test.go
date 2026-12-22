package sysinfo

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

const tcpHeader = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"

func TestListeners(t *testing.T) {
	proc := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(proc, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	line := func(local, remote, state string) string {
		return "   0: " + local + " " + remote + " " + state + " 00000000:00000000 00:00000000 00000000     0        0 16620 1\n"
	}
	write("net/tcp", tcpHeader+
		line("00000000:0016", "00000000:0000", "0A")+
		line("3500007F:0035", "00000000:0000", "0A")+
		line("0100000A:0016", "0200000A:C350", "01")) // established
	write("net/tcp6", tcpHeader+
		line("00000000000000000000000000000000:0050", "00000000000000000000000000000000:0000", "0A")+
		line("0000000000000000FFFF00000100007F:1F90", "00000000000000000000000000000000:0000", "0A"))
	write("net/udp", tcpHeader+
		line("00000000:0044", "00000000:0000", "07")+
		line("00000000:9999", "08080808:0035", "07")) // connected client

	got, err := Listeners(proc)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"tcp 0.0.0.0 22", "tcp 127.0.0.53 53", "tcp :: 80", "tcp 127.0.0.1 8080", "udp 0.0.0.0 68"}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, l := range got {
		if s := l.Proto + " " + l.Addr.String() + " " + strconv.Itoa(l.Port); s != want[i] {
			t.Errorf("%d: %s, want %s", i, s, want[i])
		}
	}
	if _, err := Listeners(t.TempDir()); err == nil {
		t.Error("a missing /proc/net/tcp was not an error")
	}
}
