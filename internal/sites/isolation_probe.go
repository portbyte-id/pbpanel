package sites

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// LoopbackProbe returns the health check of an isolation job: a GET of the site's
// "/" sent to nginx on addr (127.0.0.1:80 in production) with the site's name as
// the Host, and the status it answers. Redirects are not followed: a site that
// redirects to HTTPS answers the same 301 before and after, which is the point.
func LoopbackProbe(addr string) func(ctx context.Context, domain string) (int, error) {
	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return func(ctx context.Context, domain string) (int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/", nil)
		if err != nil {
			return 0, err
		}
		req.Host = domain
		req.Header.Set("User-Agent", "pb-panel-health-check")
		resp, err := client.Do(req)
		if err != nil {
			return 0, fmt.Errorf("probe %s via %s: %w", domain, addr, err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode, nil
	}
}
