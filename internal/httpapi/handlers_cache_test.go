package httpapi

import (
	"net/http"
	"testing"
)

// TestSiteCacheSettingsRoundTrip saves a site's cache settings and reads them back.
// A size and a zone the body leaves out take the panel's defaults.
func TestSiteCacheSettingsRoundTrip(t *testing.T) {
	h := newNginxHarness(t)
	h.mustCreate(map[string]any{"domain": "a.test", "kind": "static"})

	code, out := h.call(http.MethodGet, "/api/sites/a.test/cache", nil)
	if code != http.StatusOK || out["cache"].(map[string]any)["preset"] != "off" {
		t.Fatalf("a site with no cache setting must read as off: %d %v", code, out)
	}

	code, out = h.call(http.MethodPut, "/api/sites/a.test/cache", map[string]any{"preset": "standard"})
	if code != http.StatusOK {
		t.Fatalf("save standard: %d %v", code, out)
	}
	c := out["cache"].(map[string]any)
	if c["preset"] != "standard" || c["max_size_mb"] != float64(1024) || c["zone_mb"] != float64(10) {
		t.Fatalf("the defaults were not filled in: %v", c)
	}

	code, out = h.call(http.MethodGet, "/api/sites/a.test/cache", nil)
	if code != http.StatusOK || out["cache"].(map[string]any)["preset"] != "standard" {
		t.Fatalf("the saved settings were not read back: %d %v", code, out)
	}
}

func TestSiteCacheRefusesBadSettings(t *testing.T) {
	h := newNginxHarness(t)
	h.mustCreate(map[string]any{"domain": "a.test", "kind": "static"})

	code, out := h.call(http.MethodPut, "/api/sites/a.test/cache", map[string]any{"preset": "turbo"})
	if code != http.StatusUnprocessableEntity || out["field"] != "cache" {
		t.Fatalf("an unknown preset must be refused on the cache field: %d %v", code, out)
	}
}

func TestSitePurgeRefusesBadRequestAndStartsJob(t *testing.T) {
	h := newNginxHarness(t)
	h.mustCreate(map[string]any{"domain": "a.test", "kind": "static"})

	cases := []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"unknown scope", map[string]any{"scope": "everything"}, "scope"},
		{"url without slash", map[string]any{"scope": "url", "value": "index.html"}, "value"},
		{"prefix with quote", map[string]any{"scope": "prefix", "value": "/a'b"}, "value"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out := h.call(http.MethodPost, "/api/sites/a.test/cache/purge", tc.body)
			if code != http.StatusUnprocessableEntity || out["field"] != tc.field {
				t.Fatalf("want 422 on %s: %d %v", tc.field, code, out)
			}
		})
	}

	if code, _ := h.call(http.MethodPost, "/api/sites/nope.test/cache/purge", map[string]any{"scope": "site"}); code != http.StatusNotFound {
		t.Fatalf("a purge of an unknown site must be 404, got %d", code)
	}

	code, out := h.call(http.MethodPost, "/api/sites/a.test/cache/purge", map[string]any{"scope": "site"})
	if code != http.StatusAccepted || out["job"] == nil {
		t.Fatalf("a site purge must start a job: %d %v", code, out)
	}

	code, out = h.call(http.MethodPost, "/api/cache/purge-all", nil)
	if code != http.StatusAccepted || out["job"] == nil {
		t.Fatalf("purge-all must start a job: %d %v", code, out)
	}
}
