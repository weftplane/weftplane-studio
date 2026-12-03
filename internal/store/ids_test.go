package store

import (
	"strconv"
	"testing"
	"time"
)

func TestUUIDv7Shape(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := UUIDv7()
		if len(id) != 36 {
			t.Fatalf("malformed id %q", id)
		}
		if id[14] != '7' {
			t.Fatalf("version nibble not 7: %q", id)
		}
		if id[19] != '8' && id[19] != '9' && id[19] != 'a' && id[19] != 'b' {
			t.Fatalf("variant bits wrong: %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
}

func TestUUIDv7Monotonic(t *testing.T) {
	prev := ""
	for i := 0; i < 5000; i++ {
		id := UUIDv7()
		if prev != "" && id <= prev {
			t.Fatalf("id not strictly increasing: %q after %q", id, prev)
		}
		prev = id
	}
}

func TestUUIDv7Timestamp(t *testing.T) {
	before := time.Now().UnixMilli()
	id := UUIDv7()
	after := time.Now().UnixMilli()
	tsHex := id[0:8] + id[9:13]
	ts, err := strconv.ParseUint(tsHex, 16, 64)
	if err != nil {
		t.Fatalf("parse timestamp: %v", err)
	}
	ms := int64(ts)
	// uuidv7 ms truncation can round up past the sampled `after`.
	if ms < before || ms > after+1 {
		t.Fatalf("timestamp %d outside [%d,%d]", ms, before, after+1)
	}
}

func TestCursorRoundTrip(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	cur := EncodeCursor(now, "018f0000-0000-7000-8000-000000000000")
	gotT, gotID, err := DecodeCursor(cur)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !gotT.Equal(now) || gotID != "018f0000-0000-7000-8000-000000000000" {
		t.Fatalf("round trip mismatch: %v %q", gotT, gotID)
	}
	for _, bad := range []string{"", "!!", "eyJrIjoiIn0"} {
		if _, _, err := DecodeCursor(bad); err == nil {
			t.Fatalf("cursor %q accepted", bad)
		}
	}
	// decodable JSON but garbage id: still a 400-class invalid cursor
	if _, _, err := DecodeCursor("eyJrIjoiMjAyNi0xMS0zMFQwMDowMDowMFoiLCJpIjoibm90LWEtdXVpZCIsImQiOiJuZXh0In0"); err == nil {
		t.Fatal("garbage id accepted")
	}
}
