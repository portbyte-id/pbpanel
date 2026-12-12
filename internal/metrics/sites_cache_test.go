package metrics

import (
	"context"
	"testing"
	"time"
)

func TestSiteCacheCountsAreStoredAndRolledUp(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	now := time.Unix(1_800_000_000/siteFifteen*siteFifteen, 0)
	at := now.Unix() - siteFifteen
	key, err := d.KeyID(ctx, KindSite, "a.test")
	if err != nil {
		t.Fatal(err)
	}
	b := siteBatch{rows: []siteRow{
		{SiteMinute: SiteMinute{Domain: "a.test", Minute: at, Req: 5, Hits: 3, Misses: 1}, key: key},
		{SiteMinute: SiteMinute{Domain: "a.test", Minute: at + 60, Req: 4, Hits: 2, Misses: 2}, key: key},
	}}
	tx, err := d.SQL().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := writeSites(ctx, tx, b); err != nil {
		t.Fatal(err)
	}
	if err := rollupSites(ctx, tx, now.Unix()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var hits, misses int64
	if err := d.SQL().QueryRowContext(ctx, `SELECT hits, misses FROM site_15m WHERE key = ?`, key).Scan(&hits, &misses); err != nil {
		t.Fatal(err)
	}
	if hits != 5 || misses != 3 {
		t.Fatalf("quarter hour has %d hits, %d misses; want 5, 3", hits, misses)
	}
	s := &Service{db: d, now: func() time.Time { return now }}
	hits, misses, err = s.CacheCounts(ctx, "a.test", time.Hour)
	if err != nil || hits != 5 || misses != 3 {
		t.Fatalf("last hour = %d, %d, %v; want 5, 3", hits, misses, err)
	}
	hits, misses, err = s.CacheCounts(ctx, "none.test", time.Hour)
	if err != nil || hits != 0 || misses != 0 {
		t.Fatalf("unknown site = %d, %d, %v; want nothing", hits, misses, err)
	}
}
