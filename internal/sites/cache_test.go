package sites

import (
	"errors"
	"strings"
	"testing"

	"github.com/portbyte-id/server-panel/internal/cache"
	"github.com/portbyte-id/server-panel/internal/confedit"
	"github.com/portbyte-id/server-panel/internal/nginx"
)

func createProxyCacheSite(t *testing.T, r *rig, domain string) {
	t.Helper()
	if _, err := r.m.Create(ctx, CreateInput{Domain: domain, Kind: KindProxy, ProxyTarget: "http://127.0.0.1:3000/"}); err != nil {
		t.Fatalf("create %s: %v", domain, err)
	}
}

func TestSetCacheWritesBlockZoneAndHTTP(t *testing.T) {
	r := newRig(t)
	createProxyCacheSite(t, r, "api.test")
	if _, err := r.m.SetCache(ctx, "api.test", cache.Config{Preset: cache.PresetStandard}); err != nil {
		t.Fatalf("set cache: %v", err)
	}
	site, _ := r.fs.ReadFile(r.m.p.SiteFile("api.test"))
	if !strings.Contains(string(site), "proxy_cache pb_p_") {
		t.Errorf("the cache block does not switch the proxy cache on:\n%s", site)
	}
	httpFile, _ := r.fs.ReadFile(r.m.p.SiteHTTPFile("api.test"))
	if !strings.Contains(string(httpFile), "proxy_cache_path ") {
		t.Errorf("the zone is not in the site's http file:\n%s", httpFile)
	}
	_, proxyDir := cache.Dirs(r.m.p.CacheDir(), "api.test")
	if !r.fs.has(proxyDir) {
		t.Fatalf("the zone directory %s was not created", proxyDir)
	}
	if r.fs.owner[proxyDir] != nginx.WWWUID {
		t.Errorf("the zone directory is owned by %d, want the worker user %d", r.fs.owner[proxyDir], nginx.WWWUID)
	}
	got, err := r.m.Cache(ctx, "api.test")
	if err != nil || got.Preset != cache.PresetStandard {
		t.Fatalf("stored settings = %+v, %v", got, err)
	}
}

func TestSetCacheRollsBackWhenNginxRejects(t *testing.T) {
	r := newRig(t)
	createProxyCacheSite(t, r, "api.test")
	if _, err := r.m.SetCache(ctx, "api.test", cache.Config{Preset: cache.PresetStandard}); err != nil {
		t.Fatalf("first save: %v", err)
	}
	before, _ := r.fs.ReadFile(r.m.p.SiteHTTPFile("api.test"))
	r.ap.err = &confedit.ApplyError{Stage: confedit.StageValidate, Err: errors.New("rejected")}
	if _, err := r.m.SetCache(ctx, "api.test", cache.Config{Preset: cache.PresetMicrocache}); err == nil {
		t.Fatal("a rejected apply must fail")
	}
	got, err := r.m.Cache(ctx, "api.test")
	if err != nil || got.Preset != cache.PresetStandard {
		t.Errorf("the database was not restored: %+v, %v", got, err)
	}
	after, _ := r.fs.ReadFile(r.m.p.SiteHTTPFile("api.test"))
	if string(before) != string(after) {
		t.Errorf("the site http file changed on a rejected apply")
	}
}

func TestSetCacheInsertsBlockIntoOldSiteFileAfterHeaders(t *testing.T) {
	r := newRig(t)
	createProxyCacheSite(t, r, "api.test")
	site, _ := r.fs.ReadFile(r.m.p.SiteFile("api.test"))
	var kept []string
	for _, line := range strings.Split(string(site), "\n") {
		if strings.Contains(line, "pb:cache") {
			continue
		}
		kept = append(kept, line)
	}
	if err := r.fs.WriteFile(r.m.p.SiteFile("api.test"), []byte(strings.Join(kept, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.SetCache(ctx, "api.test", cache.Config{Preset: cache.PresetStandard}); err != nil {
		t.Fatalf("set cache on an old site file: %v", err)
	}
	after, _ := r.fs.ReadFile(r.m.p.SiteFile("api.test"))
	if !nginx.HasBlock(after, nginx.BlockCache) {
		t.Fatalf("the cache block was not inserted:\n%s", after)
	}
	if strings.Index(string(after), "pb:headers") > strings.Index(string(after), "pb:cache") {
		t.Errorf("the cache block must sit after the headers block:\n%s", after)
	}
}

func TestSetCacheOffRemovesZones(t *testing.T) {
	r := newRig(t)
	createProxyCacheSite(t, r, "api.test")
	if _, err := r.m.SetCache(ctx, "api.test", cache.Config{Preset: cache.PresetStandard}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.SetCache(ctx, "api.test", cache.Config{Preset: cache.PresetOff}); err != nil {
		t.Fatalf("switch the cache off: %v", err)
	}
	if r.fs.has(r.m.purger().SiteDir("api.test")) {
		t.Error("the zone directories are still there after the cache was switched off")
	}
}

func TestDeleteSiteRemovesZones(t *testing.T) {
	r := newRig(t)
	createProxyCacheSite(t, r, "api.test")
	if _, err := r.m.SetCache(ctx, "api.test", cache.Config{Preset: cache.PresetStandard}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Delete(ctx, "api.test"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if r.fs.has(r.m.purger().SiteDir("api.test")) {
		t.Error("the zone directories of a deleted site were left behind")
	}
}

func TestCheckPurgeScopesAndPaths(t *testing.T) {
	good := []struct {
		scope PurgeScope
		value string
	}{{PurgeScopeSite, ""}, {PurgeScopeURL, "/index.html?x=1"}, {PurgeScopePrefix, "/blog/"}}
	for _, g := range good {
		if err := CheckPurge(g.scope, g.value); err != nil {
			t.Errorf("CheckPurge(%s, %q): %v", g.scope, g.value, err)
		}
	}
	bad := []struct {
		scope PurgeScope
		value string
		field string
	}{
		{"everything", "", "scope"},
		{PurgeScopeURL, "index.html", "value"},
		{PurgeScopePrefix, "/a b", "value"},
	}
	for _, b := range bad {
		var ve *ValidationError
		if err := CheckPurge(b.scope, b.value); !errors.As(err, &ve) || ve.Field != b.field {
			t.Errorf("CheckPurge(%s, %q) = %v; want a %s error", b.scope, b.value, err, b.field)
		}
	}
}
