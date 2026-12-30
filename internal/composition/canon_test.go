package composition

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// The revision hash is taken over the canonical form of the body: two
// submissions differing only in member order or whitespace address the
// same revision (design-studio.md §3.3).
func TestRevisionHashStableAcrossMemberOrder(t *testing.T) {
	a := []byte(`{"name":"sre","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"},"tools":[` + pieceJSON("tool", "t", validPin, "clear") + `]},"values":{"logLevel":"plain:info"}}`)
	b := []byte(`{ "values" : { "logLevel" : "plain:info" } , "base" : { "tools" : [ ` + pieceJSON("tool", "t", validPin, "clear") + ` ] , "instructions" : { "inline" : "x" } , "modelProfile" : { "ref" : { "digest" : "` + validPin + `", "name" : "profile", "kind" : "prompt" } } } , "name" : "sre" }`)

	ina, err := parseDraftInput(a)
	if err != nil {
		t.Fatalf("parse a: %v", err)
	}
	inb, err := parseDraftInput(b)
	if err != nil {
		t.Fatalf("parse b: %v", err)
	}
	ba, err := buildRevisionBody(ina)
	if err != nil {
		t.Fatalf("build a: %v", err)
	}
	bb, err := buildRevisionBody(inb)
	if err != nil {
		t.Fatalf("build b: %v", err)
	}
	if !bytes.Equal(ba, bb) {
		t.Fatalf("canonical bodies differ:\n%s\n%s", ba, bb)
	}
	if revisionHash(ba) != revisionHash(bb) {
		t.Fatal("hash differs across member order")
	}
	sum := sha256.Sum256(ba)
	if revisionHash(ba) != "sha256:"+hex.EncodeToString(sum[:]) {
		t.Fatalf("hash not sha256 of canonical body: %s", revisionHash(ba))
	}
}

func TestRevisionHashDiffersOnContentChange(t *testing.T) {
	a := []byte(`{"name":"sre","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"}}}`)
	b := []byte(`{"name":"sre","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"y"}}}`)
	ba, err := buildBody(t, a)
	if err != nil {
		t.Fatalf("a: %v", err)
	}
	bb, err := buildBody(t, b)
	if err != nil {
		t.Fatalf("b: %v", err)
	}
	if revisionHash(ba) == revisionHash(bb) {
		t.Fatal("content change did not change the hash")
	}
}

func TestBodyFingerprintBindsReplayToBytes(t *testing.T) {
	if bodyFingerprint([]byte("a")) == bodyFingerprint([]byte("b")) {
		t.Fatal("fingerprints collide")
	}
	if bodyFingerprint([]byte("a")) != bodyFingerprint([]byte("a")) {
		t.Fatal("fingerprint unstable")
	}
}

func buildBody(t *testing.T, raw []byte) ([]byte, error) {
	t.Helper()
	in, err := parseDraftInput(raw)
	if err != nil {
		return nil, err
	}
	return buildRevisionBody(in)
}
