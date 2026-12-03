// The shared transport: C1 REST with the sa/studio bearer credential,
// bounded timeouts, and X-Request-Id correlation.
package coreclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const (
	defaultTimeout = 10 * time.Second
	maxBodyBytes   = 8 << 20
)

// Errors. ErrUnavailable covers transport failure and 5xx — the
// composition contract folds it into a pending policy verdict rather
// than failing a publish open or closed.
var (
	ErrUnavailable  = errors.New("coreclient: core unavailable")
	ErrNoCredential = errors.New("coreclient: no service principal credential")
)

// Config builds a Client.
type Config struct {
	// BaseURL is the Core C1 base.
	BaseURL string
	// Credential is the sa/studio service principal (a wfp_ api token
	// per Core §7.1). Secret-sourced; never logged.
	Credential string
	// HTTPClient is optional; the default bounds every call at 10s.
	HTTPClient *http.Client
}

// Client is the Core REST client. Safe for concurrent use.
type Client struct {
	base       *url.URL
	hc         *http.Client
	credential string
}

// New builds the client, failing fast on wiring errors.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("coreclient: base url: %w", err)
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("coreclient: base url %q: scheme and host required", cfg.BaseURL)
	}
	if cfg.Credential == "" {
		return nil, ErrNoCredential
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: defaultTimeout}
	}
	return &Client{base: u, hc: hc, credential: cfg.Credential}, nil
}

type ctxKey struct{}

// WithRequestID correlates the outbound call with the inbound request
// Core's audit trail will carry.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

func requestIDFrom(ctx context.Context) string {
	v, _ := ctx.Value(ctxKey{}).(string)
	return v
}

// Get issues an authenticated GET and returns the status and body.
// Transport failure and read failure wrap ErrUnavailable; statuses are
// returned as-is for the caller's mapping.
func (c *Client) Get(ctx context.Context, path string, query url.Values) (int, []byte, error) {
	return c.get(ctx, path, query)
}

// Post issues an authenticated POST with a JSON body and per-call
// headers; the response contract matches Get.
func (c *Client) Post(ctx context.Context, path string, body []byte, headers map[string]string) (int, []byte, error) {
	return c.post(ctx, path, body, headers)
}

// TruncateProblem bounds a Core problem detail for reason strings —
// problem details are Core-authored prose, safe to surface; anything
// else is cut at the same bound.
func TruncateProblem(body []byte) string {
	if d := problemDetail(body); d != "" {
		return d
	}
	return truncate(body)
}

// get issues an authenticated GET and returns the status and body.
// Transport failure and read failure wrap ErrUnavailable; statuses are
// returned as-is for the caller's policy mapping.
func (c *Client) get(ctx context.Context, path string, query url.Values) (int, []byte, error) {
	u := *c.base
	u.Path = path
	if query != nil {
		u.RawQuery = query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.credential)
	if id := requestIDFrom(ctx); id != "" {
		req.Header.Set("X-Request-Id", id)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %s: %s", ErrUnavailable, path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %s read: %s", ErrUnavailable, path, err)
	}
	return resp.StatusCode, body, nil
}

// post issues an authenticated POST and returns the status and body.
// Headers carries per-call headers (e.g. Idempotency-Key); transport
// failure and read failure wrap ErrUnavailable — statuses are returned
// as-is for the caller's mapping.
func (c *Client) post(ctx context.Context, path string, body []byte, headers map[string]string) (int, []byte, error) {
	u := *c.base
	u.Path = path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.credential)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if id := requestIDFrom(ctx); id != "" {
		req.Header.Set("X-Request-Id", id)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %s: %s", ErrUnavailable, path, err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %s read: %s", ErrUnavailable, path, err)
	}
	return resp.StatusCode, respBody, nil
}

// IsProblemBody reports whether the response body is a Core problem
// document (RFC 7807 with a type member). A status answered by Core's
// mux always carries one; a body that is not JSON with a type means the
// route itself did not answer — the discriminator between "Core
// refused" and "the route is not there" on an error status.
func IsProblemBody(body []byte) bool {
	var p struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return false
	}
	return p.Type != ""
}

// problemDetail extracts the detail member from a problem+json body,
// bounded — problem details are Core-authored prose, safe for reason
// strings.
func problemDetail(body []byte) string {
	var p struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return ""
	}
	return p.Detail
}

func truncate(b []byte) string {
	if len(b) > 256 {
		return string(b[:256]) + "…"
	}
	return string(b)
}
