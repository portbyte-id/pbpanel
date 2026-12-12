package wafmon

import (
	"testing"
	"time"
)

// observeLine is an access line in the pbpanel format, time inside the window.
const observeLine = `1.2.3.4 - - [12/Dec/2026:10:00:00 +0000] "GET /a?x=1 HTTP/1.1" 200 512 "-" "UA" rt=0.250 rid=abc`

func TestObserveSeesEveryParsedRequestOnce(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 5, 0, time.UTC)
	c := New(Options{Dir: t.TempDir(), Now: func() time.Time { return now }})

	got := make(chan Request, 16)
	c.Observe(func(r Request) { got <- r })

	c.ingest("example.com", false, []string{observeLine, "garbage line", observeLine})

	for i := range 2 {
		select {
		case r := <-got:
			// Path is the raw request target; the query is stripped only by the
			// bucket code, so subscribers must strip it themselves.
			if r.Site != "example.com" || r.Path != "/a?x=1" || r.RequestID != "abc" {
				t.Fatalf("request %d: got site=%q path=%q rid=%q", i, r.Site, r.Path, r.RequestID)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("request %d: subscriber not called", i)
		}
	}
	select {
	case r := <-got:
		t.Fatalf("unexpected extra request: %+v", r)
	case <-time.After(50 * time.Millisecond):
	}
	if d := c.ObserverDropped(); d != 0 {
		t.Fatalf("dropped = %d, want 0", d)
	}
}

func TestObserveSlowSubscriberDropsWithoutBlocking(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 5, 0, time.UTC)
	c := New(Options{Dir: t.TempDir(), Now: func() time.Time { return now }})

	block := make(chan struct{})
	defer close(block)
	c.Observe(func(Request) { <-block })

	lines := make([]string, observerBuffer+100)
	for i := range lines {
		lines[i] = observeLine
	}
	done := make(chan struct{})
	go func() {
		c.ingest("example.com", false, lines)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ingest blocked on a slow subscriber")
	}
	if d := c.ObserverDropped(); d == 0 {
		t.Fatal("expected drops for a subscriber that never reads")
	}
}
