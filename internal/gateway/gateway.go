// Package gateway is the studio-side client for the per-run lease
// exchanges and the judge's infer path (design-studio.md §5.5, C8
// token exchange + /v1/infer).
//
// Lease audiences are derived, never trusted from the manifest (§4.4):
// the run lease rides the allocated runId (wp:sbx:{runId}) and the
// judge lease the workspace (wp:studio:{workspaceId}). The studio
// identity class mints exactly those two shapes verbatim (§5.5) — no
// surface-prefix capability set — so a run-lease exchange names both
// audiences: the wp:sbx grant is the sandbox's infer/mcp capability and
// the wp:studio audience is the lease's workspace attribution (the
// gateway's tenancy source is fail-closed nil in this deployment).
// The judge lease carries origin {runId, graderId} (H-2c) so its lease
// generation is distinct from the run lease under the same workspace.
//
// D10: leases are studio tokens. No model-provider key appears anywhere
// in this package — provider keys stay in the Gateway's vault. The only
// credential held here is the studio identity-class credential (a
// projected service-account token, audience weftplane-gateway,
// kubelet-rotated), which is secret-sourced or file-sourced and never
// logged.
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/weftplane/weftplane-studio/internal/grading"
)

const (
	runAudiencePrefix   = "wp:sbx:"
	judgeAudiencePrefix = "wp:studio:"

	// refreshMargin re-exchanges a lease this long before expiry; a
	// 15-minute token outlives any single judge call by a wide margin.
	refreshMargin = 2 * time.Minute

	defaultTimeout = 10 * time.Second
	maxBodyBytes   = 8 << 20
)

// Errors. ErrUnavailable covers transport failure and 5xx (fail
// closed); ErrLeaseInvalid is the gateway's 401; ErrBudgetAbsent
// enforces §5.4's never-absent, never-unlimited rule studio-side;
// ErrRegisterRefused marks a permanent budget-register refusal (authn,
// identity class, closed run) — a wiring or run-state error, never
// retried.
var (
	ErrUnavailable     = errors.New("gateway: unavailable")
	ErrLeaseInvalid    = errors.New("gateway: lease invalid")
	ErrNoCredential    = errors.New("gateway: no service principal credential")
	ErrBudgetAbsent    = errors.New("gateway: no positive token cap after clamping")
	ErrRegisterRefused = errors.New("gateway: budget register refused")
	ErrInvalidScope    = errors.New("gateway: scope id is empty or contains a colon")
	ErrNoJudgeScope    = errors.New("gateway: judge lease scope not set on the context")
	ErrJudgeResponse   = errors.New("gateway: judge response is not a score object")
)

// RunLeaseAudience derives the run lease scope from the allocated
// runId (§5.5): wp:sbx:{runId}. A manifest-supplied audience is never
// consulted (§4.4).
func RunLeaseAudience(runID string) (string, error) {
	if !validSegment(runID) {
		return "", fmt.Errorf("%w: %q", ErrInvalidScope, runID)
	}
	return runAudiencePrefix + runID, nil
}

// JudgeLeaseAudience derives the judge lease scope for the workspace:
// wp:studio:{workspaceId} (§5.5, §4.2).
func JudgeLeaseAudience(workspaceID string) (string, error) {
	if !validSegment(workspaceID) {
		return "", fmt.Errorf("%w: %q", ErrInvalidScope, workspaceID)
	}
	return judgeAudiencePrefix + workspaceID, nil
}

// validSegment bounds the id inside a colon-scoped audience string:
// the id itself may not carry the scope separator.
func validSegment(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r == ':' || r == '/' || r < 0x21 || r > 0x7e {
			return false
		}
	}
	return true
}

// Budget is a per-run budget in openapi RunManifest.gateway.budget
// shape. CostCapMicros zero means no cost cap (the §5.4 optional
// dimension).
type Budget struct {
	TokenCap      int64  `json:"tokenCap"`
	CostCapMicros int64  `json:"costCapMicros"`
	Currency      string `json:"currency,omitempty"`
}

// Origin is the §5.5 studio attribution carried on a judge-lease
// exchange: the run the lease is minted for (its lease generation
// rides run:<runId>). GraderID is optional per-grader scoping; the run
// lease never carries one (its generation is the candidate's own
// grant).
type Origin struct {
	RunID    string `json:"runId"`
	GraderID string `json:"graderId,omitempty"`
}

// Config builds a Client.
type Config struct {
	// BaseURL is the Gateway C8 base (token exchange + infer).
	BaseURL string
	// Credential is the studio identity-class credential, presented at
	// the exchange and the budget register. Secret-sourced; never
	// logged. Ignored when CredentialFile is set.
	Credential string
	// CredentialFile is read per request so kubelet rotation of a
	// projected service-account token (audience weftplane-gateway) is
	// picked up without a restart. Preferred over Credential.
	CredentialFile string
	// HTTPClient is optional; the default bounds every call at 10s.
	HTTPClient *http.Client
	// Now overrides the clock (tests).
	Now func() time.Time
}

// Client performs the per-run lease exchanges and serves the judge's
// infer calls. Safe for concurrent use.
type Client struct {
	base       *url.URL
	hc         *http.Client
	credStatic string
	credFile   string
	now        func() time.Time

	mu      sync.Mutex
	leases  map[string]leaseEntry
	budgets map[string]Budget
}

type leaseEntry struct {
	lease     Lease
	refreshAt time.Time
}

// New builds the client, failing fast on a malformed base URL or a
// missing credential source — both are wiring errors, not runtime
// conditions.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("gateway: base url: %w", err)
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("gateway: base url %q: scheme and host required", cfg.BaseURL)
	}
	if cfg.Credential == "" && cfg.CredentialFile == "" {
		return nil, ErrNoCredential
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: defaultTimeout}
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Client{
		base:       u,
		hc:         hc,
		credStatic: cfg.Credential,
		credFile:   cfg.CredentialFile,
		now:        now,
		leases:     map[string]leaseEntry{},
		budgets:    map[string]Budget{},
	}, nil
}

// credential resolves the identity credential at call time: a
// CredentialFile is re-read every call so a kubelet-rotated projected
// token is picked up within the same process lifetime; a static
// Credential is used verbatim.
func (c *Client) credential() (string, error) {
	if c.credFile != "" {
		b, err := os.ReadFile(c.credFile)
		if err != nil {
			return "", fmt.Errorf("%w: credential file: %s", ErrNoCredential, err)
		}
		tok := strings.TrimSpace(string(b))
		if tok == "" {
			return "", fmt.Errorf("%w: credential file is empty", ErrNoCredential)
		}
		return tok, nil
	}
	if c.credStatic != "" {
		return c.credStatic, nil
	}
	return "", ErrNoCredential
}

// Lease is an exchanged token with its derived scope identity.
type Lease struct {
	Token string
	// ExpiresAt is the gateway's expiry; the token is invalid past it.
	ExpiresAt time.Time
	// Audiences are the studio lease shapes the token's aud claims
	// carry (wp:sbx:{runId} / wp:studio:{workspaceId}).
	Audiences []string
	// ScopeAudience is the derived studio-side lease identity
	// (wp:sbx:{runId} or wp:studio:{workspaceId}).
	ScopeAudience string
}

// RegisterBudget registers the run's proposed caps at the gateway
// (§5.5 OQ-studio-04): the gateway is the single clamp authority — an
// absent proposal dimension defers to its ceiling, and the response's
// applied caps are what spec.budget stamps and what the judge lease
// draws from, so they are recorded here verbatim. ForgetBudget on a
// terminal run keeps the table bounded.
func (c *Client) RegisterBudget(ctx context.Context, runID string, manifest Budget) (Budget, error) {
	cred, err := c.credential()
	if err != nil {
		return Budget{}, err
	}
	body, err := json.Marshal(struct {
		Credential    string `json:"credential"`
		RunID         string `json:"runId"`
		TokenCap      int64  `json:"tokenCap"`
		CostCapMicros int64  `json:"costCapMicros"`
	}{Credential: cred, RunID: runID, TokenCap: manifest.TokenCap, CostCapMicros: manifest.CostCapMicros})
	if err != nil {
		return Budget{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base.JoinPath("/v1/budgets/register").String(), bytes.NewReader(body))
	if err != nil {
		return Budget{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return Budget{}, fmt.Errorf("%w: budget register: %s", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return Budget{}, fmt.Errorf("%w: budget register read: %s", ErrUnavailable, err)
	}
	if resp.StatusCode == http.StatusBadRequest && strings.Contains(string(respBody), "budget-absent") {
		return Budget{}, ErrBudgetAbsent
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if resp.StatusCode >= 500 {
			return Budget{}, fmt.Errorf("%w: budget register status %d", ErrUnavailable, resp.StatusCode)
		}
		// A refusal (authn, class, closed run, bad runId) is permanent
		// for this run — surfaced with the gateway's own problem detail.
		return Budget{}, fmt.Errorf("%w: status %d: %s", ErrRegisterRefused, resp.StatusCode, truncate(respBody))
	}
	var applied struct {
		TokenCap      int64  `json:"tokenCap"`
		CostCapMicros int64  `json:"costCapMicros"`
		Currency      string `json:"currency,omitempty"`
	}
	if err := json.Unmarshal(respBody, &applied); err != nil {
		return Budget{}, fmt.Errorf("gateway: budget register decode: %w", err)
	}
	if applied.TokenCap <= 0 {
		return Budget{}, ErrBudgetAbsent
	}
	out := Budget{TokenCap: applied.TokenCap, CostCapMicros: applied.CostCapMicros, Currency: applied.Currency}
	if out.Currency == "" {
		out.Currency = manifest.Currency
	}
	c.mu.Lock()
	c.budgets[runID] = out
	c.mu.Unlock()
	return out, nil
}

// AppliedBudget returns the recorded applied budget for the run.
func (c *Client) AppliedBudget(runID string) (Budget, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.budgets[runID]
	return b, ok
}

// ForgetBudget drops the run's budget record.
func (c *Client) ForgetBudget(runID string) {
	c.mu.Lock()
	delete(c.budgets, runID)
	c.mu.Unlock()
}

// ExchangeRunLease returns the run-scoped lease token (§5.5): one
// exchange per run, cached under the runId until the refresh horizon.
// The request names both studio shapes — wp:sbx:{runId} is the
// sandbox's infer/mcp grant and wp:studio:{workspaceId} attributes the
// lease to the run's workspace (the gateway's tenancy source is
// fail-closed nil, so the run lease must be self-attributing).
func (c *Client) ExchangeRunLease(ctx context.Context, runID, workspaceID string) (Lease, error) {
	runAud, err := RunLeaseAudience(runID)
	if err != nil {
		return Lease{}, err
	}
	wsAud, err := JudgeLeaseAudience(workspaceID)
	if err != nil {
		return Lease{}, err
	}
	return c.leaseFor(ctx, "run:"+runID, runAud, []string{runAud, wsAud}, nil)
}

// ExchangeJudgeLease returns the judge lease for the workspace (§5.5):
// aud wp:studio:{workspaceId} with origin {runId, graderId} (H-2c) so
// the judge lease generation — "run:<runId>/grader:llm-judge" — is a
// DISTINCT durable lease key from the run lease's "run:<runId>": the
// judge's bind must never overwrite the run lease's registered token,
// or every post-judge case infer in the run would re-authenticate
// against a registry row that no longer names it. The grader id is the
// judge grader this client serves (the only grader that reaches the
// gateway). The cache key rides the runId, not the workspace — two
// runs share the judge audience but never the lease generation.
func (c *Client) ExchangeJudgeLease(ctx context.Context, workspaceID, runID string) (Lease, error) {
	scope, err := JudgeLeaseAudience(workspaceID)
	if err != nil {
		return Lease{}, err
	}
	return c.leaseFor(ctx, "judge:"+runID, scope, []string{scope}, &Origin{RunID: runID, GraderID: grading.LLMJudge})
}

// leaseFor serves the cache under cacheKey and exchanges through the
// wire call when past the refresh horizon. The exchange happens under
// the mutex so concurrent first calls produce one exchange, keeping
// the per-run exchange count at §5.5's bound.
func (c *Client) leaseFor(ctx context.Context, cacheKey, scope string, audiences []string, origin *Origin) (Lease, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.leases[cacheKey]; ok && c.now().Before(e.refreshAt) {
		return e.lease, nil
	}
	lease, err := c.exchange(ctx, scope, audiences, origin)
	if err != nil {
		return Lease{}, err
	}
	c.leases[cacheKey] = leaseEntry{
		lease:     lease,
		refreshAt: lease.ExpiresAt.Add(-refreshMargin),
	}
	return lease, nil
}

type leaseToken struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
	Audiences []string  `json:"audiences"`
}

// exchange is the §5.8.5 wire call: the studio identity-class
// credential in, a session-lease-scoped token out. Failures are
// problem-typed and carry only status codes and truncated response
// bodies — never the credential.
func (c *Client) exchange(ctx context.Context, scope string, audiences []string, origin *Origin) (Lease, error) {
	cred, err := c.credential()
	if err != nil {
		return Lease{}, err
	}
	reqBody := struct {
		Credential string   `json:"credential"`
		Audiences  []string `json:"audiences"`
		Origin     *Origin  `json:"origin,omitempty"`
	}{Credential: cred, Audiences: audiences, Origin: origin}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return Lease{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base.JoinPath("/v1/token/exchange").String(), bytes.NewReader(body))
	if err != nil {
		return Lease{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return Lease{}, fmt.Errorf("%w: exchange: %s", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return Lease{}, fmt.Errorf("%w: exchange read: %s", ErrUnavailable, err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return Lease{}, ErrLeaseInvalid
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if resp.StatusCode >= 500 {
			return Lease{}, fmt.Errorf("%w: exchange status %d", ErrUnavailable, resp.StatusCode)
		}
		return Lease{}, fmt.Errorf("gateway: exchange status %d: %s", resp.StatusCode, truncate(respBody))
	}
	var token leaseToken
	if err := json.Unmarshal(respBody, &token); err != nil {
		return Lease{}, fmt.Errorf("gateway: exchange decode: %w", err)
	}
	if token.Token == "" || token.ExpiresAt.IsZero() {
		return Lease{}, errors.New("gateway: exchange returned no lease token")
	}
	return Lease{
		Token:         token.Token,
		ExpiresAt:     token.ExpiresAt,
		Audiences:     token.Audiences,
		ScopeAudience: scope,
	}, nil
}

func truncate(b []byte) string {
	if len(b) > 256 {
		return string(b[:256]) + "…"
	}
	return string(b)
}
