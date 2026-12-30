package coreclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// The C1 surface under test: /v1/resolve then /v1/artifacts/{id} — the
// two proxies FetchPromptArtifact walks for a pinned prompt referral.
// Each handler records the paths it served so the tests can pin not
// just the verdict but which legs were (or were not) walked.

const (
	pinDigest   = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	otherDigest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

const goodDescriptor = `{"name":"triage-prompt","description":"triage helper",` +
	`"modelHints":{"providers":["Gateway","openai"]},` +
	`"templates":[{"name":"main","body":"you are the triage agent"}]}`

// resolveServer serves the resolve leg (answering with resolveDigest,
// which need not equal the pin) and the detail leg with the given
// versions JSON at detailStatus.
func resolveServer(t *testing.T, resolveDigest string, detailStatus int, versionsJSON string, hits *map[string]int) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/resolve", func(w http.ResponseWriter, r *http.Request) {
		(*hits)["/v1/resolve"]++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"artifactId":"art-1","versionId":"v1","version":"3","digest":"` + resolveDigest + `","repo":"ws/triage-prompt","manifestMediaType":"application/vnd.oci.image.manifest.v1+json","policyState":"clear","resolvedTag":"v3"}`))
	})
	mux.HandleFunc("/v1/artifacts/art-1", func(w http.ResponseWriter, r *http.Request) {
		(*hits)["/v1/artifacts/art-1"]++
		if detailStatus != http.StatusOK {
			w.WriteHeader(detailStatus)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"descriptor":` + goodDescriptor + `,"versions":` + versionsJSON + `}`))
	})
	return httptest.NewServer(mux)
}

func newClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	c, err := New(Config{BaseURL: srv.URL, Credential: "sa-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestFetchPromptArtifact_Happy(t *testing.T) {
	hits := map[string]int{}
	srv := resolveServer(t, pinDigest, http.StatusOK, `[{"digest":"`+pinDigest+`"}]`, &hits)
	defer srv.Close()

	art, err := newClient(t, srv).FetchPromptArtifact(context.Background(), "ws-1", "triage-prompt", pinDigest)
	if err != nil {
		t.Fatalf("FetchPromptArtifact: %v", err)
	}
	if art.Name != "triage-prompt" || art.Description != "triage helper" {
		t.Fatalf("descriptor identity not carried: %+v", art)
	}
	if art.Digest != pinDigest {
		t.Fatalf("digest %q, want the pin", art.Digest)
	}
	if art.ModelHints == nil || len(art.ModelHints.Providers) != 2 || art.ModelHints.Providers[0] != "Gateway" {
		t.Fatalf("model hints not carried: %+v", art.ModelHints)
	}
	if len(art.Templates) != 1 || art.Templates[0].Body != "you are the triage agent" {
		t.Fatalf("templates not carried: %+v", art.Templates)
	}
	if hits["/v1/resolve"] != 1 || hits["/v1/artifacts/art-1"] != 1 {
		t.Fatalf("proxy legs walked wrong: %v", hits)
	}
}

func TestFetchPromptArtifact_ResolveDigestMismatchRefused(t *testing.T) {
	// The resolve proxy answers for the name but at a different digest
	// than pinned — the pin does not exist; refuse before the detail
	// leg is ever walked.
	hits := map[string]int{}
	srv := resolveServer(t, otherDigest, http.StatusOK, `[{"digest":"`+otherDigest+`"}]`, &hits)
	defer srv.Close()

	_, err := newClient(t, srv).FetchPromptArtifact(context.Background(), "ws-1", "triage-prompt", pinDigest)
	if !errors.Is(err, ErrPieceUnresolvable) || !strings.Contains(err.Error(), "does not match pinned") {
		t.Fatalf("want ErrPieceUnresolvable digest-mismatch, got %v", err)
	}
	if hits["/v1/artifacts/art-1"] != 0 {
		t.Fatalf("detail leg must not be walked on a mismatched resolve: %v", hits)
	}
}

func TestFetchPromptArtifact_NonLatestPinRefused(t *testing.T) {
	// The detail surface serves the latest version's descriptor only;
	// a pin on an older version cannot be honored — refuse, never
	// serve the latest body under an old pin.
	hits := map[string]int{}
	srv := resolveServer(t, pinDigest, http.StatusOK, `[{"digest":"`+otherDigest+`"}]`, &hits)
	defer srv.Close()

	_, err := newClient(t, srv).FetchPromptArtifact(context.Background(), "ws-1", "triage-prompt", pinDigest)
	if !errors.Is(err, ErrPieceUnresolvable) || !strings.Contains(err.Error(), "is not the artifact's latest version") {
		t.Fatalf("want ErrPieceUnresolvable non-latest refusal, got %v", err)
	}
}

func TestFetchPromptArtifact_EmptyVersionsRefused(t *testing.T) {
	// No versions array, no verification: the pinned digest has
	// nothing to be checked against, and serving the descriptor would
	// be a silent latest-substitution. Fail closed.
	hits := map[string]int{}
	srv := resolveServer(t, pinDigest, http.StatusOK, `[]`, &hits)
	defer srv.Close()

	_, err := newClient(t, srv).FetchPromptArtifact(context.Background(), "ws-1", "triage-prompt", pinDigest)
	if !errors.Is(err, ErrPieceUnresolvable) || !strings.Contains(err.Error(), "no resolvable versions") {
		t.Fatalf("want ErrPieceUnresolvable empty-versions refusal, got %v", err)
	}
}

func TestFetchPromptArtifact_ResolveNotFoundRefused(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/resolve", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	_, err := newClient(t, srv).FetchPromptArtifact(context.Background(), "ws-1", "absent", pinDigest)
	if !errors.Is(err, ErrPieceUnresolvable) {
		t.Fatalf("want ErrPieceUnresolvable for a 404 resolve, got %v", err)
	}
}

func TestFetchPromptArtifact_DetailNotFoundOrGoneRefused(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusGone} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			hits := map[string]int{}
			srv := resolveServer(t, pinDigest, status, `[{"digest":"`+pinDigest+`"}]`, &hits)
			defer srv.Close()

			_, err := newClient(t, srv).FetchPromptArtifact(context.Background(), "ws-1", "triage-prompt", pinDigest)
			if !errors.Is(err, ErrPieceUnresolvable) {
				t.Fatalf("want ErrPieceUnresolvable for a %d detail lookup, got %v", status, err)
			}
		})
	}
}

// Compile-time guard: the query contract (workspace/type/name/digest)
// is load-bearing on Core's side — assert the resolve leg received it.
func TestFetchPromptArtifact_ResolveQueryCarriesPin(t *testing.T) {
	var got url.Values
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/resolve", func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"artifactId":"art-1","digest":"` + pinDigest + `","policyState":"clear"}`))
	})
	mux.HandleFunc("/v1/artifacts/art-1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"descriptor":` + goodDescriptor + `,"versions":[{"digest":"` + pinDigest + `"}]}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	if _, err := newClient(t, srv).FetchPromptArtifact(context.Background(), "ws-9", "triage-prompt", pinDigest); err != nil {
		t.Fatalf("FetchPromptArtifact: %v", err)
	}
	if got.Get("workspace") != "ws-9" || got.Get("type") != "prompt" || got.Get("name") != "triage-prompt" || got.Get("digest") != pinDigest {
		t.Fatalf("resolve query lost the pin: %v", got)
	}
}
