// Package config loads the ConfigMap-shaped environment. Everything here
// is a reference or a limit — credential material arrives via
// secret-sourced env vars (the DSN, the Core service principal) and is
// never logged.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"
)

// RoleCapabilities maps each role to the capabilities it is granted. The
// table ships as data: the ConfigMap carries the authoritative mapping so
// ratification of the author role cannot require a code change.
type RoleCapabilities map[string][]string

// DefaultRoleCapabilities is the alpha mapping. It is a fallback for
// dev runs; the chart renders the same table into the ConfigMap.
const DefaultRoleCapabilities = `{
  "viewer":    ["drafts:read", "evalsets:read", "runs:read", "workflows:read"],
  "author":    ["drafts:read", "evalsets:read", "runs:read", "workflows:read",
                "drafts:write", "evalsets:write", "runs:write", "transcripts:read", "workflows:write"],
  "deployer":  ["drafts:read", "evalsets:read", "runs:read", "workflows:read",
                "drafts:write", "evalsets:write", "runs:write", "transcripts:read", "workflows:write"],
  "publisher": ["drafts:read", "evalsets:read", "runs:read", "workflows:read",
                "drafts:write", "evalsets:write", "runs:write", "transcripts:read", "workflows:write",
                "publish"],
  "admin":     ["drafts:read", "evalsets:read", "runs:read", "workflows:read",
                "drafts:write", "evalsets:write", "runs:write", "transcripts:read", "workflows:write",
                "publish"]
}`

// Config is the resolved process configuration.
type Config struct {
	APIPort int
	OpsPort int

	// TLS material paths for the API listener. Both empty = plaintext
	// (dev only; in-cluster runs refuse).
	TLSCert string
	TLSKey  string

	DatabaseURL string

	// Core C1 base URL and its JWKS surface; the audience studio accepts
	// on access JWTs (Core mints aud=weftplane-core).
	CoreURL     string
	CoreJWKSURL string
	JWTAudience string

	// Issuer pinned on access JWTs (fail closed when set). Core's mint
	// carries no iss, so the default empty means no iss constraint.
	JWTIssuer string

	// Bind host for both listeners; "" binds all interfaces. In-cluster
	// scope control is the chart's NetworkPolicy, not the bind address.
	BindHost string

	// Gateway C8 base URL (token exchange + infer).
	GatewayURL string

	// GatewayCredentialFile is read per request as the gateway leg's
	// studio identity-class credential: a projected service-account
	// token (audience weftplane-gateway) whose kubelet rotation is
	// picked up without a restart. Required in-cluster when GatewayURL
	// is set — the wfp_ service principal authenticates only against
	// Core, never the gateway exchange.
	GatewayCredentialFile string

	// ServicePrincipal is the sa/studio credential (secret-sourced).
	// Never logged.
	ServicePrincipal string

	// JWKS cache staleness bound. The platform pattern keeps the last
	// snapshot on refresh failure; the bound itself never exceeds
	// MaxJWKSCacheTTL.
	JWKSCacheTTL time.Duration

	// Core introspection staleness bound (resolved role re-check).
	IntrospectionTTL time.Duration

	// How long the last-known role may be reused when introspection
	// fails; older than this denies.
	IntrospectionStaleness time.Duration

	RoleCapabilities RoleCapabilities

	RedactionRuleset int

	RunConcurrencyDefault int
	RunConcurrencyCap     int

	WorkspaceSandboxLimit int
	SandboxTTLDefault     time.Duration
	SandboxTTLMax         time.Duration

	BudgetTokenCapDefault      int64
	BudgetCostCapMicrosDefault int64

	CaseTimeout time.Duration

	StoreTranscripts     bool
	TranscriptMessageCap int

	// Per-principal API edge rate limits (requests per minute, §7.4).
	RateLimitRunStarts int
	RateLimitWrites    int
	RateLimitReads     int

	// RetentionDays bounds transcripts/run-results retention (default 90,
	// chart-bounded to at most MaxRetentionDays).
	RetentionDays int

	// Secure flag on the rotating-refresh cookie (wfp_studio_srt). False
	// is a plaintext dev posture; the chart sets true for the TLS API.
	CookieSecure bool

	// PickupEnabled gates the operator token-pickup flow (POST
	// /auth/login). Disabled deployments answer 404 there and report it
	// via GET /auth/config.
	PickupEnabled bool

	// StaticDir serves the built SPA from disk (web/dist). Empty means
	// embedded-only: the binary answers 503 on static routes when the
	// SPA was not compiled in.
	StaticDir string

	// ExecutorEnabled drives the §5.2 run lifecycle at boot. The real
	// adapters require the full spoke set: an enabled executor without
	// STUDIO_CORE_URL, STUDIO_SERVICE_PRINCIPAL, or STUDIO_GATEWAY_URL
	// fails fast at boot.
	ExecutorEnabled bool
}

// MaxJWKSCacheTTL caps the JWKS staleness bound: a longer cache would let
// a rotated-away key keep validating past the platform budget.
const MaxJWKSCacheTTL = 60 * time.Second

// MaxRetentionDays is the chart-bounded retention ceiling (design-studio
// §4.8).
const MaxRetentionDays = 365

// Load resolves the environment into a Config, failing on malformed
// values (fail fast at startup, not at first use).
func Load() (Config, error) {
	cfg := Config{
		TLSCert:                    os.Getenv("STUDIO_TLS_CERT"),
		TLSKey:                     os.Getenv("STUDIO_TLS_KEY"),
		DatabaseURL:                os.Getenv("STUDIO_DATABASE_URL"),
		CoreURL:                    os.Getenv("STUDIO_CORE_URL"),
		CoreJWKSURL:                os.Getenv("STUDIO_CORE_JWKS_URL"),
		JWTAudience:                envStr("STUDIO_JWT_AUDIENCE", "weftplane-core"),
		JWTIssuer:                  os.Getenv("STUDIO_JWT_ISSUER"),
		BindHost:                   os.Getenv("STUDIO_BIND_HOST"),
		GatewayURL:                 os.Getenv("STUDIO_GATEWAY_URL"),
		GatewayCredentialFile:      os.Getenv("STUDIO_GATEWAY_CREDENTIAL_FILE"),
		ServicePrincipal:           os.Getenv("STUDIO_SERVICE_PRINCIPAL"),
		StoreTranscripts:           true,
		TranscriptMessageCap:       16 * 1024,
		RunConcurrencyDefault:      4,
		RunConcurrencyCap:          16,
		WorkspaceSandboxLimit:      3,
		RedactionRuleset:           1,
		BudgetTokenCapDefault:      200000,
		BudgetCostCapMicrosDefault: 5000000,
		RateLimitRunStarts:         10,
		RateLimitWrites:            60,
		RateLimitReads:             300,
		RetentionDays:              90,
		PickupEnabled:              true,
	}
	var err error
	if cfg.APIPort, err = envInt("STUDIO_API_PORT", 9447); err != nil {
		return cfg, err
	}
	if cfg.OpsPort, err = envInt("STUDIO_OPS_PORT", 8082); err != nil {
		return cfg, err
	}
	if cfg.APIPort <= 0 || cfg.OpsPort <= 0 {
		return cfg, fmt.Errorf("config: ports must be positive")
	}
	if cfg.APIPort == cfg.OpsPort {
		return cfg, fmt.Errorf("config: api and ops ports must differ")
	}
	if cfg.JWKSCacheTTL, err = envSeconds("STUDIO_JWKS_CACHE_SECONDS", 60*time.Second); err != nil {
		return cfg, err
	}
	if cfg.JWKSCacheTTL > MaxJWKSCacheTTL {
		return cfg, fmt.Errorf("config: JWKS cache TTL %s exceeds the %s staleness bound", cfg.JWKSCacheTTL, MaxJWKSCacheTTL)
	}
	if cfg.IntrospectionTTL, err = envSeconds("STUDIO_INTROSPECTION_CACHE_SECONDS", 60*time.Second); err != nil {
		return cfg, err
	}
	if cfg.IntrospectionStaleness, err = envSeconds("STUDIO_INTROSPECTION_STALENESS_SECONDS", 60*time.Second); err != nil {
		return cfg, err
	}
	if cfg.RedactionRuleset, err = envInt("STUDIO_REDACTION_RULESET", 1); err != nil {
		return cfg, err
	}
	if cfg.RunConcurrencyDefault, err = envInt("STUDIO_RUN_CONCURRENCY_DEFAULT", 4); err != nil {
		return cfg, err
	}
	if cfg.RunConcurrencyCap, err = envInt("STUDIO_RUN_CONCURRENCY_CAP", 16); err != nil {
		return cfg, err
	}
	if cfg.RunConcurrencyDefault > cfg.RunConcurrencyCap {
		return cfg, fmt.Errorf("config: run concurrency default exceeds cap")
	}
	if cfg.WorkspaceSandboxLimit, err = envInt("STUDIO_WORKSPACE_SANDBOX_LIMIT", 3); err != nil {
		return cfg, err
	}
	if cfg.BudgetTokenCapDefault, err = envInt64("STUDIO_BUDGET_TOKEN_CAP_DEFAULT", 200000); err != nil {
		return cfg, err
	}
	if cfg.BudgetCostCapMicrosDefault, err = envInt64("STUDIO_BUDGET_COST_CAP_MICROS_DEFAULT", 5000000); err != nil {
		return cfg, err
	}
	if cfg.SandboxTTLDefault, err = envDuration("STUDIO_SANDBOX_TTL_DEFAULT", 2*time.Hour); err != nil {
		return cfg, err
	}
	if cfg.SandboxTTLMax, err = envDuration("STUDIO_SANDBOX_TTL_MAX", 8*time.Hour); err != nil {
		return cfg, err
	}
	if cfg.SandboxTTLDefault > cfg.SandboxTTLMax {
		return cfg, fmt.Errorf("config: sandbox TTL default %s exceeds max %s", cfg.SandboxTTLDefault, cfg.SandboxTTLMax)
	}
	if cfg.CaseTimeout, err = envDuration("STUDIO_CASE_TIMEOUT", 120*time.Second); err != nil {
		return cfg, err
	}
	if cfg.StoreTranscripts, err = envBool("STUDIO_STORE_TRANSCRIPTS", true); err != nil {
		return cfg, err
	}
	if cfg.CookieSecure, err = envBool("STUDIO_COOKIE_SECURE", false); err != nil {
		return cfg, err
	}
	if cfg.PickupEnabled, err = envBool("STUDIO_PICKUP_ENABLED", true); err != nil {
		return cfg, err
	}
	cfg.StaticDir = os.Getenv("STUDIO_STATIC_DIR")
	if cfg.TranscriptMessageCap, err = envInt("STUDIO_TRANSCRIPT_MESSAGE_CAP", 16*1024); err != nil {
		return cfg, err
	}
	if cfg.RateLimitRunStarts, err = envInt("STUDIO_RATE_LIMIT_RUN_STARTS", 10); err != nil {
		return cfg, err
	}
	if cfg.RateLimitWrites, err = envInt("STUDIO_RATE_LIMIT_WRITES", 60); err != nil {
		return cfg, err
	}
	if cfg.RateLimitReads, err = envInt("STUDIO_RATE_LIMIT_READS", 300); err != nil {
		return cfg, err
	}
	if cfg.RateLimitRunStarts <= 0 || cfg.RateLimitWrites <= 0 || cfg.RateLimitReads <= 0 {
		return cfg, fmt.Errorf("config: rate limits must be positive")
	}
	if cfg.RetentionDays, err = envInt("STUDIO_RETENTION_DAYS", 90); err != nil {
		return cfg, err
	}
	if cfg.RetentionDays < 1 || cfg.RetentionDays > MaxRetentionDays {
		return cfg, fmt.Errorf("config: retention days must be between 1 and %d", MaxRetentionDays)
	}
	if cfg.ExecutorEnabled, err = envBool("STUDIO_EXECUTOR_ENABLED", false); err != nil {
		return cfg, err
	}
	if cfg.RoleCapabilities, err = roleTable(os.Getenv("STUDIO_ROLE_CAPABILITIES")); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// roleTable parses the role→capability JSON table; empty falls back to
// the built-in alpha mapping.
func roleTable(v string) (RoleCapabilities, error) {
	if v == "" {
		v = DefaultRoleCapabilities
	}
	var t RoleCapabilities
	if err := json.Unmarshal([]byte(v), &t); err != nil {
		return nil, fmt.Errorf("config: role capability table is not valid JSON: %w", err)
	}
	if len(t) == 0 {
		return nil, fmt.Errorf("config: role capability table is empty")
	}
	return t, nil
}

func envStr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("config: %s must be an integer", key)
	}
	return n, nil
}

func envInt64(key string, def int64) (int64, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("config: %s must be an integer", key)
	}
	return n, nil
}

func envBool(key string, def bool) (bool, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("config: %s must be a boolean", key)
	}
	return b, nil
}

func envSeconds(key string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("config: %s must be a positive integer (seconds)", key)
	}
	return time.Duration(n) * time.Second, nil
}

func envDuration(key string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("config: %s must be a positive duration", key)
	}
	return d, nil
}
