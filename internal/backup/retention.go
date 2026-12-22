package backup

import (
	"fmt"
	"slices"
	"time"
)

// Retention is how many days, weeks and months keep their newest archive.
type Retention struct {
	Daily   int `json:"keep_daily"`
	Weekly  int `json:"keep_weekly"`
	Monthly int `json:"keep_monthly"`
}

// keepSet is the archives retention holds on to: the newest of each of the last
// Daily days, Weekly ISO weeks and Monthly months that have one, and always the
// newest of all. Periods are UTC, so a clock change never merges or splits one.
func keepSet(archives []Archive, r Retention) map[int64]bool {
	sorted := slices.Clone(archives)
	slices.SortFunc(sorted, func(a, b Archive) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return int(b.ID - a.ID)
	})
	keep := map[int64]bool{}
	if len(sorted) > 0 {
		keep[sorted[0].ID] = true
	}
	bucket := func(limit int, period func(time.Time) string) {
		seen := map[string]bool{}
		for _, a := range sorted {
			if len(seen) >= limit {
				return
			}
			p := period(a.CreatedAt.UTC())
			if !seen[p] {
				seen[p] = true
				keep[a.ID] = true
			}
		}
	}
	bucket(r.Daily, func(t time.Time) string { return t.Format("2006-01-02") })
	bucket(r.Weekly, func(t time.Time) string {
		y, w := t.ISOWeek()
		return fmt.Sprintf("%d-%02d", y, w)
	})
	bucket(r.Monthly, func(t time.Time) string { return t.Format("2006-01") })
	return keep
}
