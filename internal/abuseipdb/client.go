// Package abuseipdb is a minimal client for the two AbuseIPDB v2 calls the panel
// makes. Nothing is sent unless the operator sets an API key.
package abuseipdb

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL is the public API.
const DefaultBaseURL = "https://api.abuseipdb.com/api/v2"

// Client calls AbuseIPDB with one API key.
type Client struct {
	Key     string
	BaseURL string
	HTTP    *http.Client
}

// New returns a Client for key.
func New(key string) *Client {
	return &Client{Key: key, BaseURL: DefaultBaseURL, HTTP: &http.Client{Timeout: 10 * time.Second}}
}

// Check returns the abuse confidence score of an address, 0 to 100.
func (c *Client) Check(ctx context.Context, ip netip.Addr) (int, error) {
	q := url.Values{"ipAddress": {ip.String()}, "maxAgeInDays": {"90"}}
	var out struct {
		Data struct {
			Score int `json:"abuseConfidenceScore"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/check?"+q.Encode(), nil, &out); err != nil {
		return 0, err
	}
	return out.Data.Score, nil
}

// Report files one address under the given categories.
func (c *Client) Report(ctx context.Context, ip netip.Addr, categories []int, comment string) error {
	ids := make([]string, len(categories))
	for i, n := range categories {
		ids[i] = strconv.Itoa(n)
	}
	form := url.Values{"ip": {ip.String()}, "categories": {strings.Join(ids, ",")}, "comment": {comment}}
	return c.do(ctx, http.MethodPost, "/report", form, nil)
}

func (c *Client) do(ctx context.Context, method, path string, form url.Values, out any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Key", c.Key)
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("abuseipdb: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("abuseipdb: %s", res.Status)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out); err != nil {
		return fmt.Errorf("abuseipdb: read the answer: %w", err)
	}
	return nil
}
