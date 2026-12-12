package sites

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestHTTPCheckFollowsRedirectsAndStopsOffHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/old":
			w.Header().Set("Location", "/new")
			w.WriteHeader(http.StatusMovedPermanently)
		case "/new":
			w.Header().Set("X-Test", "ok")
			w.WriteHeader(http.StatusOK)
		case "/ext":
			w.Header().Set("Location", "http://other.example/x")
			w.WriteHeader(http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	saved := checkPorts
	checkPorts.HTTP = u.Port()
	defer func() { checkPorts = saved }()

	r := newRig(t)
	createStatic(t, r, "a.test")

	chain, err := r.m.HTTPCheck(ctx, "a.test", CheckRequest{Path: "/old"})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if len(chain.Chain) != 2 || chain.Chain[0].Status != 301 || chain.Chain[1].Status != 200 || chain.Stopped != "" {
		t.Fatalf("chain = %+v", chain)
	}
	found := false
	for _, h := range chain.Headers {
		if h.Name == "X-Test" && h.Value == "ok" {
			found = true
		}
	}
	if !found {
		t.Errorf("final headers miss X-Test: %+v", chain.Headers)
	}

	off, err := r.m.HTTPCheck(ctx, "a.test", CheckRequest{Path: "/ext"})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if off.Stopped != "other_host" || len(off.Chain) != 1 || !off.Chain[0].NotFollowed {
		t.Errorf("a redirect to another host must be reported, not followed: %+v", off)
	}
}

func TestHTTPCheckRefusesRelativeOrSpacedPath(t *testing.T) {
	r := newRig(t)
	createStatic(t, r, "a.test")
	if _, err := r.m.HTTPCheck(ctx, "a.test", CheckRequest{Path: "old"}); err == nil {
		t.Error("a path must start with /")
	}
}
