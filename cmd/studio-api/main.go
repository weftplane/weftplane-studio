// Command studio-api is Studio's entry point. :9447 is the TLS REST API
// (OpenAPI 3.1 at /openapi.json); :8082 is the unauthenticated ops
// surface (/healthz, /readyz, /metrics) — the only unauthenticated
// endpoints.
//
// Environment: STUDIO_DATABASE_URL (required; secret-sourced DSN for the
// studio schema), STUDIO_TLS_CERT + STUDIO_TLS_KEY (required in-cluster;
// plaintext is a dev posture that logs loudly), STUDIO_CORE_URL (required
// in-cluster) + STUDIO_CORE_JWKS_URL (defaults to Core's well-known
// path), STUDIO_GATEWAY_URL, STUDIO_SERVICE_PRINCIPAL (secret-sourced
// sa/studio credential; never logged), STUDIO_EXECUTOR_ENABLED (§5.2 run
// driver; default off until the Core sandbox route and eval adapter are
// deployed), plus the run-limit / TTL / budget / redaction defaults in
// internal/config.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/weftplane/weftplane-studio/internal/authz"
	"github.com/weftplane/weftplane-studio/internal/config"
	"github.com/weftplane/weftplane-studio/internal/coreclient"
	"github.com/weftplane/weftplane-studio/internal/executor"
	"github.com/weftplane/weftplane-studio/internal/gateway"
	"github.com/weftplane/weftplane-studio/internal/grading"
	"github.com/weftplane/weftplane-studio/internal/ratelimit"
	"github.com/weftplane/weftplane-studio/internal/redaction"
	"github.com/weftplane/weftplane-studio/internal/store"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("studio-api failed", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	inCluster := os.Getenv("KUBERNETES_SERVICE_HOST") != ""
	if err := validatePosture(cfg, inCluster, log); err != nil {
		return err
	}
	// Canary verification of the compiled redaction ruleset: a failure
	// means the ruleset diverged from the Lens corpus — refuse to serve
	// rather than persist unredacted data.
	if err := redaction.SelfCheck(); err != nil {
		return fmt.Errorf("redaction self-check: %w", err)
	}

	st, err := store.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return err
	}
	rctx, rcancel := context.WithCancel(ctx)
	retDone := make(chan struct{})
	go func() {
		defer close(retDone)
		st.RunRetention(rctx, cfg.RetentionDays, time.Hour, func(res store.PurgeResult, err error) {
			if err != nil {
				log.Warn("retention sweep failed", "err", err)
				return
			}
			if res.Results > 0 || res.Transcripts > 0 {
				log.Info("retention sweep", "results", res.Results, "transcripts", res.Transcripts)
			}
		})
	}()
	defer func() {
		rcancel()
		<-retDone
	}()

	jwksURL := cfg.CoreJWKSURL
	if jwksURL == "" {
		jwksURL = strings.TrimSuffix(cfg.CoreURL, "/") + "/.well-known/jwks.json"
	}
	verifier := authz.NewVerifier(jwksURL, cfg.JWTAudience, cfg.JWKSCacheTTL,
		authz.WithIssuer(cfg.JWTIssuer))
	introspector := authz.NewIntrospector(cfg.CoreURL, cfg.IntrospectionTTL,
		authz.WithStaleness(cfg.IntrospectionStaleness))
	table, err := authz.NewTable(cfg.RoleCapabilities)
	if err != nil {
		return err
	}
	authorizer := authz.New(verifier, introspector, table)
	authorizer.Limiter = ratelimit.New(ratelimit.Limits{
		RunStarts: cfg.RateLimitRunStarts,
		Writes:    cfg.RateLimitWrites,
		Reads:     cfg.RateLimitReads,
	}, nil)

	policy, gw, err := wireSpokes(cfg, log)
	if err != nil {
		return err
	}
	// The concrete gateway client is the judge; the assignment waits for
	// a non-nil client so a missing one stays a true-nil interface (a
	// typed nil would defeat the registry's not-configured check).
	var judge grading.JudgeClient
	if gw != nil {
		judge = gw
	}

	var execLoop *executor.Loop
	if cfg.ExecutorEnabled {
		// The real adapters ride the collaborators wireSpokes built; an
		// unset Core or Gateway URL is a wiring error — New fails fast on
		// the missing dep rather than holding every run honest. Eval
		// sessions go to the candidate's in-sandbox endpoint, whose
		// materialized definition carries the resolved model and
		// instructions, so no eval-model env is required.
		if policy == nil {
			return errors.New("executor: STUDIO_CORE_URL and STUDIO_SERVICE_PRINCIPAL are required when STUDIO_EXECUTOR_ENABLED is set: sandbox provisioning has no Core client")
		}
		var eval executor.EvalClient = &executor.SandboxEval{}
		execLoop, err = executor.New(executor.LoopDeps{
			Backend:       st,
			Gateway:       gw,
			Judge:         judge,
			Core:          &executor.CoreSandbox{Client: policy, Definitions: st},
			Eval:          eval,
			Registry:      policy,
			TranscriptCap: cfg.TranscriptMessageCap,
		})
		if err != nil {
			return fmt.Errorf("executor: %w", err)
		}
	}
	deps := apiDeps{
		store:   st,
		auth:    authorizer,
		policy:  policy,
		gateway: gw,
		judge:   judge,
	}

	apiSrv := &http.Server{
		Handler:           apiHandler(cfg, deps, log),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	opsSrv := &http.Server{
		Handler:           opsHandler(st),
		ReadHeaderTimeout: 5 * time.Second,
		// Same budget as the API server: the unauthenticated ops surface
		// must not hold slow connections either.
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	apiLn, err := listenAPI(cfg, inCluster)
	if err != nil {
		return err
	}
	opsLn, err := listenOps(cfg)
	if err != nil {
		return err
	}
	tlsEnabled := cfg.TLSCert != "" && cfg.TLSKey != ""

	errCh := make(chan error, 3)
	go func() {
		if err := apiSrv.Serve(apiLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	go func() {
		if err := opsSrv.Serve(opsLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	if execLoop != nil {
		go func() {
			// Start returns ctx.Err() on the graceful-stop signal; only
			// an unexpected abort reaches the error channel.
			if err := execLoop.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
				errCh <- err
			}
		}()
	}

	log.Info("studio-api serving",
		"api_port", cfg.APIPort, "ops_port", cfg.OpsPort,
		"tls", tlsEnabled)

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := apiSrv.Shutdown(shutdownCtx); err != nil {
		log.Warn("api listener shutdown", "err", err)
	}
	if err := opsSrv.Shutdown(shutdownCtx); err != nil {
		log.Warn("ops listener shutdown", "err", err)
	}
	return nil
}

func validatePosture(cfg config.Config, inCluster bool, log *slog.Logger) error {
	if cfg.DatabaseURL == "" {
		return errors.New("STUDIO_DATABASE_URL is required (secret-sourced DSN for the studio schema)")
	}
	if !inCluster {
		if cfg.TLSCert == "" || cfg.TLSKey == "" {
			log.Warn("no TLS material: the API listener is plaintext (dev posture; refused in-cluster)")
		}
		if cfg.CoreURL == "" {
			log.Warn("STUDIO_CORE_URL unset: every authenticated request will fail closed")
		}
		return nil
	}
	if cfg.TLSCert == "" || cfg.TLSKey == "" {
		return errors.New("STUDIO_TLS_CERT/STUDIO_TLS_KEY are required when running in-cluster: the API surface is TLS")
	}
	if cfg.CoreURL == "" {
		return errors.New("STUDIO_CORE_URL is required when running in-cluster: authn has no JWKS source")
	}
	if cfg.ServicePrincipal == "" {
		return errors.New("STUDIO_SERVICE_PRINCIPAL is required when running in-cluster: policy, catalog, and grading have no credential")
	}
	if cfg.GatewayURL != "" && cfg.GatewayCredentialFile == "" {
		return errors.New("STUDIO_GATEWAY_CREDENTIAL_FILE is required when running in-cluster with STUDIO_GATEWAY_URL: the gateway exchange reviews a projected service-account token (audience weftplane-gateway), not the wfp_ core principal")
	}
	return nil
}

// wireSpokes builds the Core and Gateway collaborators the module
// surfaces and executor share. Core takes the sa/studio principal; the
// gateway leg takes the projected service-account token file (audience
// weftplane-gateway — the exchange TokenReviews it, and the SA name is
// the studio identity class); a missing one is a dev posture with
// typed fallbacks (composition's zero-config policy and catalog,
// grading's not-configured verdicts) — validatePosture refuses it
// in-cluster.
func wireSpokes(cfg config.Config, log *slog.Logger) (*coreclient.Client, *gateway.Client, error) {
	if cfg.ServicePrincipal == "" {
		log.Warn("STUDIO_SERVICE_PRINCIPAL unset: policy/catalog relay and grading run in their not-configured postures")
	}
	var policy *coreclient.Client
	if cfg.CoreURL != "" && cfg.ServicePrincipal != "" {
		c, err := coreclient.New(coreclient.Config{BaseURL: cfg.CoreURL, Credential: cfg.ServicePrincipal})
		if err != nil {
			return nil, nil, err
		}
		policy = c
	}
	var gw *gateway.Client
	if cfg.GatewayURL != "" && (cfg.ServicePrincipal != "" || cfg.GatewayCredentialFile != "") {
		c, err := gateway.New(gateway.Config{
			BaseURL:        cfg.GatewayURL,
			Credential:     cfg.ServicePrincipal,
			CredentialFile: cfg.GatewayCredentialFile,
		})
		if err != nil {
			return nil, nil, err
		}
		gw = c
	}
	return policy, gw, nil
}

func listenAPI(cfg config.Config, inCluster bool) (net.Listener, error) {
	if cfg.TLSCert == "" || cfg.TLSKey == "" {
		if inCluster {
			return nil, errors.New("in-cluster runs require TLS material")
		}
		return net.Listen("tcp", net.JoinHostPort(cfg.BindHost, strconv.Itoa(cfg.APIPort)))
	}
	cert, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
	if err != nil {
		return nil, fmt.Errorf("load TLS material: %w", err)
	}
	return tls.Listen("tcp", net.JoinHostPort(cfg.BindHost, strconv.Itoa(cfg.APIPort)), &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
	})
}

func listenOps(cfg config.Config) (net.Listener, error) {
	return net.Listen("tcp", net.JoinHostPort(cfg.BindHost, strconv.Itoa(cfg.OpsPort)))
}
