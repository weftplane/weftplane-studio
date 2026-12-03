// Canonical JSON: the revision hash is taken over the canonical form of
// the revision body, so two submissions that differ only in member order
// or whitespace address the same revision. Numbers keep their submitted
// spelling (decoded as json.Number), keys are sorted, no HTML escaping.
package composition

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// decodeCanonical parses raw JSON into a canonicalizable value:
// objects become map[string]any (sorted on re-encode), numbers keep
// their exact submitted text.
func decodeCanonical(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// canonicalJSON renders v deterministically: compact, sorted keys,
// escaped per RFC 8259 without HTML escaping.
func canonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// CanonicalJSON renders raw JSON in the canonical form content
// addresses are taken over: number spelling preserved (json.Number),
// object keys sorted, compact, no HTML escaping, trailing newline
// trimmed. This is the byte-parity form the operator re-hashes
// spec.definition against (canonicalSandboxDefinition).
func CanonicalJSON(raw []byte) ([]byte, error) {
	v, err := decodeCanonical(raw)
	if err != nil {
		return nil, err
	}
	return canonicalJSON(v)
}

// revisionHash returns the sha256 content address of a canonical body.
func revisionHash(canonical []byte) string {
	sum := sha256.Sum256(canonical)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// bodyFingerprint fingerprints a raw request for idempotency replay
// binding: a key re-presented with different bytes is a client error.
func bodyFingerprint(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
