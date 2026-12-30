// Package authz authenticates requests against Core-issued access JWTs
// and enforces the role→capability table. Deny-by-default: no valid
// session is a 401; a valid session without the capability is a 403.
package authz

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ErrInvalidToken is the single failure shape presented to callers — the
// reason never distinguishes tampering from staleness.
var ErrInvalidToken = errors.New("authz: invalid token")

// Claims is the subset of the Core access-JWT payload studio reads.
type Claims struct {
	Subject   string `json:"sub"`
	Type      string `json:"typ"` // user | service_account
	Session   string `json:"sid"`
	Issuer    string `json:"iss"`
	NotBefore int64  `json:"nbf"`
	Expires   int64  `json:"exp"`
	Audience  string `json:"aud"`
}

type jwk struct {
	KID string `json:"kid"`
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	Alg string `json:"alg"`
	Use string `json:"use"`
}

type jwksDoc struct {
	Keys []jwk `json:"keys"`
}

// Verifier validates ES256 access JWTs against Core's JWKS. The key set
// is refreshed in TTL cycles: at most one fetch per staleness bound no
// matter what arrives — a kid absent from a fresh snapshot is refused
// without a fetch (the bound is the negative cache), and a failed
// refresh consumes the cycle with the last snapshot kept. A key rotated
// away therefore stops validating within one ttl, and a key published
// mid-cycle lands at the next boundary, at most one ttl late. The fetch
// itself runs outside the verifier mutex and is single-flighted.
type Verifier struct {
	jwksURL  string
	audience string
	issuer   string
	client   *http.Client
	ttl      time.Duration

	// fetch is indirected so tests can count fetches without a server.
	fetch func(context.Context) (map[string]*ecdsa.PublicKey, error)

	mu    sync.Mutex
	keys  map[string]*ecdsa.PublicKey
	stamp time.Time
	cycle chan struct{} // closed when the in-flight refresh lands; nil when idle

	// With no cached snapshot a failed fetch backs off instead of retrying
	// in a hot loop; lastFail/lastErr are cleared by the next success.
	failureBackoff time.Duration
	lastFail       time.Time
	lastErr        error
}

const jwksFailureBackoff = time.Second

// VerifierOption adjusts a verifier before first use.
type VerifierOption func(*Verifier)

// WithIssuer pins the expected iss claim: tokens without exactly this
// issuer are refused. Core's mint carries no iss (sub/typ/sid/iat/exp/aud
// per the platform contract), so the default is no iss constraint; set
// this to fail closed once an issuer exists or a fronting issuer is
// introduced.
func WithIssuer(iss string) VerifierOption {
	return func(v *Verifier) { v.issuer = iss }
}

// clockSkew is the leeway allowed on nbf, matching the small drift a
// signing side may have when it stamps the claim.
const clockSkew = 30 * time.Second

// NewVerifier builds a verifier. ttl is the staleness bound (capped by
// config before this point).
func NewVerifier(jwksURL, audience string, ttl time.Duration, opts ...VerifierOption) *Verifier {
	v := &Verifier{
		jwksURL:        jwksURL,
		audience:       audience,
		client:         &http.Client{Timeout: 5 * time.Second},
		ttl:            ttl,
		failureBackoff: jwksFailureBackoff,
	}
	if jwksURL == "" {
		// No source (static verifier): every cycle fails and the loaded
		// keys stay authoritative — never a nil-fetch panic.
		v.fetch = func(context.Context) (map[string]*ecdsa.PublicKey, error) {
			return nil, errors.New("authz: no JWKS source")
		}
	} else {
		v.fetch = v.fetchJWKS
	}
	for _, opt := range opts {
		opt(v)
	}
	return v
}

// Verify checks the token's ES256 signature, expiry, audience, nbf (when
// present), and — when pinned — issuer.
func (v *Verifier) Verify(ctx context.Context, token string, now time.Time) (Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Claims{}, ErrInvalidToken
	}
	var h struct {
		Alg string `json:"alg"`
		KID string `json:"kid"`
	}
	hb, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(hb, &h) != nil {
		return Claims{}, ErrInvalidToken
	}
	if h.Alg != "ES256" || h.KID == "" {
		return Claims{}, ErrInvalidToken
	}
	key, err := v.keyFor(ctx, h.KID)
	if err != nil {
		return Claims{}, ErrInvalidToken
	}

	// Core mints the JOSE raw r||s form (auth.rawSignature) — 64 bytes,
	// never DER. VerifyASN1 here would reject every live core token; the
	// test signer's DER form was the only thing that ever validated.
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != 64 {
		return Claims{}, ErrInvalidToken
	}
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(key, digest(parts[0], parts[1]), r, s) {
		return Claims{}, ErrInvalidToken
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Claims{}, ErrInvalidToken
	}
	var c Claims
	if json.Unmarshal(payload, &c) != nil {
		return Claims{}, ErrInvalidToken
	}
	if c.Expires <= now.Unix() || c.Audience != v.audience {
		return Claims{}, ErrInvalidToken
	}
	if v.issuer != "" && c.Issuer != v.issuer {
		return Claims{}, ErrInvalidToken
	}
	// nbf is optional (Core's mint carries none); when present, the skew
	// allowance keeps just-signed tokens valid under signing-side drift.
	if c.NotBefore != 0 && now.Add(clockSkew).Unix() < c.NotBefore {
		return Claims{}, ErrInvalidToken
	}
	return c, nil
}

func digest(header, payload string) []byte {
	sum := sha256.Sum256([]byte(header + "." + payload))
	return sum[:]
}

// keyFor returns the key for kid under TTL-cycle refresh gating: a kid
// absent from a fresh snapshot is refused without a fetch, and at most
// one refresh cycle runs per staleness bound — concurrent waiters join
// the in-flight cycle, the fetch itself runs outside the mutex, and a
// failed cycle is consumed (the old keys stay authoritative until the
// next boundary, degraded-fresh). With no snapshot, a failed fetch
// fails closed and suppresses refetches for failureBackoff, so callers
// get a prompt error instead of spinning on a dead JWKS source.
func (v *Verifier) keyFor(ctx context.Context, kid string) (*ecdsa.PublicKey, error) {
	for {
		v.mu.Lock()
		if v.keys != nil && time.Since(v.stamp) < v.ttl {
			key, ok := v.keys[kid]
			v.mu.Unlock()
			if !ok {
				// Refused straight from the fresh snapshot: a garbage-kid
				// spray can neither drive egress nor allocate per-kid state.
				return nil, fmt.Errorf("authz: unknown kid %q", kid)
			}
			return key, nil
		}
		if v.keys == nil && v.lastErr != nil && time.Since(v.lastFail) < v.failureBackoff {
			err := v.lastErr
			v.mu.Unlock()
			return nil, fmt.Errorf("authz: jwks unavailable: %w", err)
		}
		if v.cycle != nil {
			done := v.cycle
			v.mu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		done := make(chan struct{})
		v.cycle = done
		v.mu.Unlock()

		keys, err := v.fetch(ctx)

		v.mu.Lock()
		if err == nil {
			v.keys = keys
			v.stamp = time.Now()
			v.lastFail = time.Time{}
			v.lastErr = nil
		} else if v.keys != nil {
			// Consume the cycle even on failure: the stale snapshot stays
			// authoritative until the next boundary, so a failing JWKS
			// source cannot be probed at line rate either.
			v.stamp = time.Now()
		} else {
			v.lastFail = time.Now()
			v.lastErr = err
		}
		v.cycle = nil
		v.mu.Unlock()
		close(done)
	}
}

func (v *Verifier) fetchJWKS(ctx context.Context) (map[string]*ecdsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, nil)
	if err != nil {
		return nil, fmt.Errorf("authz: jwks request: %w", err)
	}
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("authz: jwks fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("authz: jwks status %d", resp.StatusCode)
	}
	var doc jwksDoc
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, fmt.Errorf("authz: jwks decode: %w", err)
	}
	keys := make(map[string]*ecdsa.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kty != "EC" || k.Crv != "P-256" {
			continue
		}
		x, err1 := base64.RawURLEncoding.DecodeString(k.X)
		y, err2 := base64.RawURLEncoding.DecodeString(k.Y)
		if err1 != nil || err2 != nil || len(x) == 0 || len(y) == 0 {
			continue
		}
		pub := &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(x),
			Y:     new(big.Int).SetBytes(y),
		}
		if !pub.Curve.IsOnCurve(pub.X, pub.Y) {
			continue
		}
		keys[k.KID] = pub
	}
	return keys, nil
}

// VerifyKey is a statically loaded verification key (tests, offline
// postures).
type VerifyKey struct {
	KID string
	PEM []byte
}

// StaticVerifier builds a Verifier-equivalent from pinned keys. It
// satisfies the same Verify signature via the verifier interface.
func StaticVerifier(keys []VerifyKey, audience string) (*Verifier, error) {
	v := NewVerifier("", audience, time.Hour)
	v.keys = make(map[string]*ecdsa.PublicKey, len(keys))
	for _, k := range keys {
		block, _ := pem.Decode(k.PEM)
		if block == nil {
			return nil, errors.New("authz: no PEM block in verification key")
		}
		any, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("authz: parse verification key: %w", err)
		}
		pub, ok := any.(*ecdsa.PublicKey)
		if !ok || pub.Curve != elliptic.P256() {
			return nil, errors.New("authz: verification key must be EC P-256")
		}
		v.keys[k.KID] = pub
	}
	v.stamp = time.Now()
	return v, nil
}
