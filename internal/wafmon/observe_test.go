package wafmon

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestObserveDeliversParsedRequests checks the X2 seam end to end: a line appended
// to a site log reaches a subscriber after one poll.
func TestObserveDeliversParsedRequests(t *testing.T) {
	dir := t.TempDir()
	line := `203.0.113.5 - - [12/Dec/2026:10:00:00 +0000] "GET /x?y=1 HTTP/1.1" 200 12 "https://ref.example/" "curl/8.4.0" rt=0.001 rid=a`
	if err := os.WriteFile(filepath.Join(dir, "ex.test.access.log"), []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := New(Options{Dir: dir, AppsecDir: t.TempDir()})
	got := make(chan Request, 4)
	c.Observe(func(r Request) { got <- r })
	c.Poll()
	select {
	case r := <-got:
		if r.Site != "ex.test" || r.Path != "/x?y=1" || r.IP != "203.0.113.5" || r.Status != 200 || r.Agent != "curl/8.4.0" {
			t.Fatalf("subscriber got %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("subscriber was not called")
	}
}

// TestObserveDropsWhenASubscriberStalls checks that a stalled subscriber costs its
// own surplus and never blocks the collector.
func TestObserveDropsWhenASubscriberStalls(t *testing.T) {
	c := New(Options{Dir: t.TempDir(), AppsecDir: t.TempDir()})
	block := make(chan struct{})
	defer close(block)
	c.Observe(func(Request) { <-block })

	done := make(chan struct{})
	go func() {
		c.emit(make([]Request, observerBuffer+2000))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("emit blocked on a stalled subscriber")
	}
	if c.ObserverDropped() < 1000 {
		t.Fatalf("dropped = %d, want at least 1000", c.ObserverDropped())
	}
}
