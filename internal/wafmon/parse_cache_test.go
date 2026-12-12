package wafmon

import "testing"

// The cs= field is optional: lines written before it existed, and lines that
// carry it, must both parse, and the other fields must read the same.
func TestParseAccessCacheStatusOptional(t *testing.T) {
	const prefix = `203.0.113.7 - - [12/Dec/2026:10:00:00 +0000] "GET /blog HTTP/1.1" 200 512 "-" "curl/8" `
	cases := []struct {
		name  string
		line  string
		cache string
		ms    float64
		urt   bool
	}{
		{"before cs field", prefix + `rt=0.012 rid=abc urt="0.010"`, "", 12, true},
		{"hit", prefix + `rt=0.001 rid=abc urt="-" cs=HIT`, "HIT", 1, false},
		{"miss with retry", prefix + `rt=0.050 rid=abc urt="0.010, 0.004" cs=MISS`, "MISS", 50, true},
		{"bypass", prefix + `rt=0.020 rid=abc urt="0.018" cs=BYPASS`, "BYPASS", 20, true},
		{"not through cache", prefix + `rt=0.002 rid=abc urt="-" cs=-`, "-", 2, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, ok := ParseAccess(c.line)
			if !ok {
				t.Fatalf("line did not parse: %s", c.line)
			}
			if r.Cache != c.cache {
				t.Errorf("Cache = %q, want %q", r.Cache, c.cache)
			}
			if r.Path != "/blog" || r.Status != 200 || r.Bytes != 512 || r.RequestID != "abc" {
				t.Errorf("other fields changed: %+v", r)
			}
			if r.MS != c.ms {
				t.Errorf("MS = %v, want %v", r.MS, c.ms)
			}
			if r.hasURT != c.urt {
				t.Errorf("hasURT = %v, want %v", r.hasURT, c.urt)
			}
		})
	}
}

func TestMinuteCountsCacheHitsAndMisses(t *testing.T) {
	var m Minute
	for _, status := range []string{"HIT", "STALE", "UPDATING", "REVALIDATED", "MISS", "EXPIRED", "BYPASS", ""} {
		m.add(Request{Status: 200, Cache: status})
	}
	if m.Hits != 4 || m.Misses != 2 || m.Req != 8 {
		t.Fatalf("hits %d, misses %d of %d requests; want 4, 2 of 8", m.Hits, m.Misses, m.Req)
	}
}
