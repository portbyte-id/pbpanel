package abuseipdb

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"testing"
)

func TestCheckAndReport(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.String()+" "+r.Header.Get("Key")+" "+string(body))
		if r.URL.Path == "/check" {
			_, _ = io.WriteString(w, `{"data":{"abuseConfidenceScore":93}}`)
		}
	}))
	defer srv.Close()
	c := New("secret")
	c.BaseURL = srv.URL
	ip := netip.MustParseAddr("203.0.113.9")

	score, err := c.Check(context.Background(), ip)
	if err != nil || score != 93 {
		t.Fatalf("check = %d %v", score, err)
	}
	if err := c.Report(context.Background(), ip, []int{18, 22}, "x"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET /check?ipAddress=203.0.113.9&maxAgeInDays=90 secret ",
		"POST /report secret categories=18%2C22&comment=x&ip=203.0.113.9",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("requests = %q", got)
	}
}

func TestErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c := New("k")
	c.BaseURL = srv.URL
	if _, err := c.Check(context.Background(), netip.MustParseAddr("203.0.113.9")); err == nil {
		t.Fatal("want an error")
	}
}
