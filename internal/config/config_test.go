package config

import (
	"testing"
	"time"
)

func withEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	for _, k := range []string{"STUDIO_API_PORT", "STUDIO_OPS_PORT", "STUDIO_JWKS_CACHE_SECONDS",
		"STUDIO_ROLE_CAPABILITIES", "STUDIO_SANDBOX_TTL_DEFAULT", "STUDIO_SANDBOX_TTL_MAX",
		"STUDIO_REDACTION_RULESET", "STUDIO_CASE_TIMEOUT", "STUDIO_JWT_AUDIENCE",
		"STUDIO_JWT_ISSUER", "STUDIO_BIND_HOST", "STUDIO_INTROSPECTION_CACHE_SECONDS",
		"STUDIO_INTROSPECTION_STALENESS_SECONDS", "STUDIO_COOKIE_SECURE",
		"STUDIO_PICKUP_ENABLED", "STUDIO_STATIC_DIR", "STUDIO_EXECUTOR_ENABLED"} {
		t.Setenv(k, "")
	}
	for k, v := range kv {
		t.Setenv(k, v)
	}
}

func TestLoadDefaults(t *testing.T) {
	withEnv(t, nil)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.APIPort != 9447 || cfg.OpsPort != 8082 {
		t.Fatalf("ports: %d/%d", cfg.APIPort, cfg.OpsPort)
	}
	if cfg.JWKSCacheTTL != 60*time.Second {
		t.Fatalf("jwks ttl: %s", cfg.JWKSCacheTTL)
	}
	if cfg.SandboxTTLDefault != 2*time.Hour || cfg.SandboxTTLMax != 8*time.Hour {
		t.Fatalf("ttl defaults: %s/%s", cfg.SandboxTTLDefault, cfg.SandboxTTLMax)
	}
	if cfg.CaseTimeout != 120*time.Second {
		t.Fatalf("case timeout: %s", cfg.CaseTimeout)
	}
	if cfg.RedactionRuleset != 1 {
		t.Fatalf("ruleset: %d", cfg.RedactionRuleset)
	}
	if _, ok := cfg.RoleCapabilities["viewer"]; !ok {
		t.Fatal("default role table missing viewer")
	}
	if cfg.JWTAudience != "weftplane-core" {
		t.Fatalf("audience: %s", cfg.JWTAudience)
	}
	if cfg.JWTIssuer != "" || cfg.BindHost != "" {
		t.Fatalf("issuer/bind host defaults: %q/%q", cfg.JWTIssuer, cfg.BindHost)
	}
	if cfg.IntrospectionTTL != 60*time.Second || cfg.IntrospectionStaleness != 60*time.Second {
		t.Fatalf("introspection bounds: %s/%s", cfg.IntrospectionTTL, cfg.IntrospectionStaleness)
	}
	if !cfg.PickupEnabled || cfg.CookieSecure || cfg.StaticDir != "" {
		t.Fatalf("session defaults: pickup=%v secure=%v static=%q", cfg.PickupEnabled, cfg.CookieSecure, cfg.StaticDir)
	}
	if cfg.ExecutorEnabled {
		t.Fatal("executor must default off until the sandbox route and eval adapter deploy")
	}
}

func TestLoadOverrides(t *testing.T) {
	withEnv(t, map[string]string{
		"STUDIO_API_PORT":                        "10447",
		"STUDIO_REDACTION_RULESET":               "2",
		"STUDIO_SANDBOX_TTL_DEFAULT":             "1h",
		"STUDIO_JWT_AUDIENCE":                    "weftplane-studio",
		"STUDIO_JWT_ISSUER":                      "https://core.example",
		"STUDIO_BIND_HOST":                       "127.0.0.1",
		"STUDIO_INTROSPECTION_STALENESS_SECONDS": "30",
		"STUDIO_COOKIE_SECURE":                   "true",
		"STUDIO_PICKUP_ENABLED":                  "false",
		"STUDIO_STATIC_DIR":                      "/srv/web",
		"STUDIO_EXECUTOR_ENABLED":                "true",
	})
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.APIPort != 10447 || cfg.RedactionRuleset != 2 || cfg.SandboxTTLDefault != time.Hour {
		t.Fatalf("override lost: %+v", cfg)
	}
	if cfg.JWTIssuer != "https://core.example" || cfg.BindHost != "127.0.0.1" || cfg.IntrospectionStaleness != 30*time.Second {
		t.Fatalf("knob override lost: %+v", cfg)
	}
	if !cfg.CookieSecure || cfg.PickupEnabled || cfg.StaticDir != "/srv/web" {
		t.Fatalf("session knob override lost: %+v", cfg)
	}
	if !cfg.ExecutorEnabled {
		t.Fatal("executor override lost")
	}
}

func TestLoadRejectsMalformed(t *testing.T) {
	cases := map[string]map[string]string{
		"bad port":         {"STUDIO_API_PORT": "banana"},
		"same ports":       {"STUDIO_API_PORT": "8082", "STUDIO_OPS_PORT": "8082"},
		"jwks over cap":    {"STUDIO_JWKS_CACHE_SECONDS": "120"},
		"bad role table":   {"STUDIO_ROLE_CAPABILITIES": "{not json"},
		"empty role table": {"STUDIO_ROLE_CAPABILITIES": "{}"},
		"bad ttl":          {"STUDIO_SANDBOX_TTL_DEFAULT": "always"},
		"ttl order":        {"STUDIO_SANDBOX_TTL_DEFAULT": "9h", "STUDIO_SANDBOX_TTL_MAX": "8h"},
		"zero staleness":   {"STUDIO_INTROSPECTION_STALENESS_SECONDS": "0"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			withEnv(t, env)
			if _, err := Load(); err == nil {
				t.Fatalf("%s: expected error", name)
			}
		})
	}
}

func TestRoleTableFromConfig(t *testing.T) {
	withEnv(t, map[string]string{
		"STUDIO_ROLE_CAPABILITIES": `{"viewer":["drafts:read"],"author":["drafts:read","drafts:write"]}`,
	})
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(cfg.RoleCapabilities) != 2 {
		t.Fatalf("roles: %v", cfg.RoleCapabilities)
	}
	if cfg.RoleCapabilities["viewer"][0] != "drafts:read" {
		t.Fatalf("viewer caps: %v", cfg.RoleCapabilities["viewer"])
	}
}
