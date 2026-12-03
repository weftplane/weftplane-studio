package store

// Shared page cursor: an opaque base64url JSON {k,i,d} keyset token, the
// C1 convention. Every list surface keys on (timestamptz desc, uuid desc)
// and pages forward.

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ErrInvalidCursor marks a decodable-but-garbage cursor: a 400, not a
// cast-error 500.
var ErrInvalidCursor = errors.New("store: invalid cursor")

type pageCursor struct {
	K string `json:"k"`
	I string `json:"i"`
	D string `json:"d"`
}

// EncodeCursor renders the cursor for a page whose last row has sort key
// t and id id.
func EncodeCursor(t time.Time, id string) string {
	b, _ := json.Marshal(pageCursor{K: t.UTC().Format(time.RFC3339Nano), I: id, D: "next"})
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCursor parses a cursor. The id is validated as a UUID shape here
// so the query's ::uuid cast can never fail at runtime.
func DecodeCursor(s string) (time.Time, string, error) {
	var c pageCursor
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &c) != nil {
		return time.Time{}, "", ErrInvalidCursor
	}
	if !uuidShape(c.I) || c.D != "next" {
		return time.Time{}, "", ErrInvalidCursor
	}
	t, err := time.Parse(time.RFC3339Nano, c.K)
	if err != nil {
		return time.Time{}, "", ErrInvalidCursor
	}
	return t, c.I, nil
}

func uuidShape(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !isHex(c) {
				return false
			}
		}
	}
	return true
}

func isHex(c rune) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// NewRequestID returns a fresh request id for responses that arrive
// without an echoable X-Request-Id.
func NewRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("store: crypto/rand unavailable: %v", err))
	}
	return "req_" + hex.EncodeToString(b[:])
}
