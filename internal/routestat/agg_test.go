package routestat

import (
	"fmt"
	"testing"
	"time"
)

var base = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func sample(site, path string, at time.Time, rtMS float64, status int) Sample {
	return Sample{Site: site, Time: at, Method: "GET", Path: path, Status: status,
		RID: fmt.Sprintf("r%d", at.UnixNano()), IP: "203.0.113.9",
		RTMS: rtMS, HasRT: true}
}

func TestRouteTotalsAndSlowCount(t *testing.T) {
	a := New(Options{})
	a.Add(sample("s", "/slow.php?id=1", base, 1500, 200))
	a.Add(sample("s", "/slow.php?id=2", base.Add(time.Second), 1200, 500))
	a.Add(sample("s", "/fast.php", base.Add(2*time.Second), 5, 200))
	b := a.Snapshot(base.Add(10 * time.Minute))
	if len(b.Hours) != 1 || b.Hours[0].Closed {
		t.Fatalf("want one open hour, got %+v", b.Hours)
	}
	slow := b.Hours[0].Rows["/slow.php"]
	if slow.Count != 2 || slow.Slow != 2 || slow.S5xx != 1 || slow.RTMax != 1500 {
		t.Fatalf("slow route = %+v", slow)
	}
	if got := b.Hours[0].Rows["/fast.php"]; got.Count != 1 || got.Slow != 0 {
		t.Fatalf("fast route = %+v", got)
	}
}

func TestEvictionKeepsTotalsExact(t *testing.T) {
	a := New(Options{Routes: 2})
	a.Add(sample("s", "/a", base, 10, 200))
	a.Add(sample("s", "/b", base, 900, 200))
	a.Add(sample("s", "/c", base, 50, 200)) // evicts /a (least total) into (other)
	rows := a.Snapshot(base).Hours[0].Rows
	if _, ok := rows["/a"]; ok {
		t.Fatal("least-total route should be evicted from the table")
	}
	if rows[OtherRoute].Count != 1 || rows[OtherRoute].RTSum != 10 {
		t.Fatalf("(other) = %+v", rows[OtherRoute])
	}
	var total int64
	for _, r := range rows {
		total += r.Count
	}
	if total != 3 {
		t.Fatalf("table sums to %d requests, want 3", total)
	}
}

func TestSealCommitAndWatermark(t *testing.T) {
	wm := int64(0)
	a := New(Options{Watermark: func(string) int64 { return wm }})
	a.Add(sample("s", "/x", base, 20, 200))
	closed := a.Snapshot(base.Add(2 * time.Hour))
	if len(closed.Hours) != 1 || !closed.Hours[0].Closed {
		t.Fatalf("hour should be sealed once it ended: %+v", closed.Hours)
	}
	// A late sample for a sealed hour is dropped and counted.
	a.Add(sample("s", "/x", base.Add(time.Minute), 20, 200))
	if a.Late() != 1 {
		t.Fatalf("late = %d, want 1", a.Late())
	}
	a.Commit(closed, map[string]int64{"s": closed.Hours[0].Start})
	if got := a.Snapshot(base.Add(2 * time.Hour)).Hours; len(got) != 0 {
		t.Fatalf("committed hour should be dropped, still have %d", len(got))
	}
	// After a restart the same hour is replayed from the log; the watermark
	// keeps it from being counted again.
	wm = closed.Hours[0].Start
	a2 := New(Options{Watermark: func(string) int64 { return wm }})
	a2.Add(sample("s", "/x", base, 20, 200))
	if got := a2.Snapshot(base.Add(10 * time.Minute)).Hours; len(got) != 0 {
		t.Fatalf("replayed hour at the watermark must not be kept, got %d", len(got))
	}
}

func TestSlowKeepsTopNWithoutDuplicates(t *testing.T) {
	a := New(Options{SlowKeep: 3})
	for i := 0; i < 10; i++ {
		a.Add(sample("s", fmt.Sprintf("/p/%d", i), base.Add(time.Duration(i)*time.Second), float64(100*(i+1)), 200))
	}
	// The same request again (a replayed line) must not take a second slot.
	dup := sample("s", "/p/9", base.Add(9*time.Second), 1000, 200)
	a.Add(dup)
	items := a.Snapshot(base).Slow[0].Items
	if len(items) != 3 {
		t.Fatalf("kept %d, want 3", len(items))
	}
	min := items[0].RTMS
	for _, it := range items {
		if it.RTMS < min {
			min = it.RTMS
		}
		if it.RTMS < 800 {
			t.Fatalf("a faster request survived: %+v", it)
		}
	}
	if min != 800 {
		t.Fatalf("slowest three should be 1000,900,800; min is %v", min)
	}
}

func TestSlowStoresNoQueryAndTruncatedIP(t *testing.T) {
	a := New(Options{})
	a.Add(sample("s", "/reset/Qx9mZ2lL8pRt4vWz1sYb?email=a@b.c", base, 2000, 200))
	it := a.Snapshot(base).Slow[0].Items[0]
	if it.Path != "/reset/Qx9mZ2lL8pRt4vWz1sYb" {
		t.Fatalf("path kept its query: %q", it.Path)
	}
	if it.IP != "203.0.113.0" {
		t.Fatalf("ip = %q, want truncated", it.IP)
	}
	if it.Route != "/reset/:tok" {
		t.Fatalf("route = %q", it.Route)
	}
}
