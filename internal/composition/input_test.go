package composition

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// The pin matrix (design-studio.md §3.2): every referral must pin
// sha256:[a-f0-9]{64}; tool referrals may carry the sha256:external
// sentinel plus a provenance URI; violations are 422
// studio-pin-invalid naming the piece.
func TestPinMatrix(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantStatus int
		wantType   string
		wantPiece  string
	}{
		{
			name: "valid tool pin",
			body: `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"},"tools":[` + pieceJSON("tool", "k", validPin, "clear") + `]}}`,
		},
		{
			name: "external sentinel with provenance",
			body: `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"},"tools":[` + extToolJSON("k") + `]}}`,
		},
		{
			name:       "sentinel on non-tool",
			body:       `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"},"skills":[` + pieceJSON("skill", "skill-one", "sha256:external", "clear") + `]}}`,
			wantStatus: 422, wantType: "studio-pin-invalid", wantPiece: "skill-one",
		},
		{
			name: "mcp rides the tools list",
			body: `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"},"tools":[` + pieceJSON("mcp", "mcp-one", validPin, "pending") + `]}}`,
		},
		{
			name:       "floating version tag",
			body:       `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"},"tools":[` + pieceJSON("tool", "k", "v2.1.0", "clear") + `]}}`,
			wantStatus: 422, wantType: "studio-pin-invalid", wantPiece: "k",
		},
		{
			name:       "truncated digest",
			body:       `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"},"tools":[` + pieceJSON("tool", "k", "sha256:abc", "clear") + `]}}`,
			wantStatus: 422, wantType: "studio-pin-invalid", wantPiece: "k",
		},
		{
			name:       "uppercase hex rejected",
			body:       `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"},"tools":[` + pieceJSON("tool", "k", "sha256:77AB00000000000000000000000000000000000000000000000000000000000b", "clear") + `]}}`,
			wantStatus: 422, wantType: "studio-pin-invalid", wantPiece: "k",
		},
		{
			name:       "model profile floating tag",
			body:       `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"latest"}},"instructions":{"inline":"x"}}}`,
			wantStatus: 422, wantType: "studio-pin-invalid", wantPiece: "profile",
		},
		{
			name:       "skill may not ride tools",
			body:       `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"},"tools":[` + pieceJSON("skill", "skill-one", validPin, "clear") + `]}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name:       "missing policy_state",
			body:       `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"},"tools":[{"kind":"tool","name":"k","digest":"` + validPin + `","resolved_at":"2026-11-17T10:12:00Z"}]}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name:       "values literal without prefix",
			body:       `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"}},"values":{"apiKey":"sk-live-raw-key"}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name: "secretKeyRef and plain values pass",
			body: `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"}},"values":{"logLevel":"plain:info","apiKey":"secretKeyRef:provider-credentials/key"}}`,
		},
		{
			name: "inline model profile passes",
			body: `{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":"x"}}}`,
		},
		{
			name:       "inline model profile requires model",
			body:       `{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway"}},"instructions":{"inline":"x"}}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name:       "model profile ref and inline are mutually exclusive",
			body:       `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"},"inline":{"provider":"Gateway","model":"m"}},"instructions":{"inline":"x"}}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name: "instructions ref passes",
			body: `{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"ref":{"kind":"prompt","name":"instr","digest":"` + validPin + `"}}}}`,
		},
		{
			name:       "instructions ref wrong kind",
			body:       `{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"ref":{"kind":"tool","name":"instr","digest":"` + validPin + `"}}}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name:       "instructions ref missing name",
			body:       `{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"ref":{"kind":"prompt","digest":"` + validPin + `"}}}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name:       "instructions ref floating digest",
			body:       `{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"ref":{"kind":"prompt","name":"instr","digest":"latest"}}}}`,
			wantStatus: 422, wantType: "studio-pin-invalid", wantPiece: "instr",
		},
		{
			name:       "instructions inline and ref are mutually exclusive",
			body:       `{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":"x","ref":{"kind":"prompt","name":"instr","digest":"` + validPin + `"}}}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name:       "instructions require inline or ref",
			body:       `{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{}}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name:       "model profile ref name invalid",
			body:       `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"ab","digest":"` + validPin + `"}},"instructions":{"inline":"x"}}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name:       "instructions ref name invalid",
			body:       `{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"ref":{"kind":"prompt","name":"ab","digest":"` + validPin + `"}}}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name:       "non-tool referral name too short",
			body:       `{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":"x"},"skills":[` + pieceJSON("skill", "ab", validPin, "clear") + `]}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name:       "non-tool referral name invalid grammar",
			body:       `{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":"x"},"tools":[` + pieceJSON("mcp", "mcp_one", validPin, "clear") + `]}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name:       "tool referral name control character",
			body:       `{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":"x"},"tools":[{"kind":"tool","name":"bad\u0001name","digest":"` + validPin + `","resolved_at":"2026-11-17T10:12:00Z","policy_state":"clear"}]}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name: "non-tool referral name at 63 characters passes",
			body: `{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":"x"},"skills":[` + pieceJSON("skill", strings.Repeat("a", 63), validPin, "clear") + `]}}`,
		},
		{
			name:       "missing base",
			body:       `{"name":"d"}`,
			wantStatus: 400, wantType: "invalid-input",
		},
		{
			name:       "missing name",
			body:       `{"base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"}}}`,
			wantStatus: 400, wantType: "invalid-input",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseDraftInput([]byte(tc.body))
			if tc.wantStatus == 0 {
				if err != nil {
					t.Fatalf("unexpected rejection: %v", err)
				}
				return
			}
			ie, ok := err.(*inputError)
			if !ok {
				t.Fatalf("want inputError, got %v", err)
			}
			if ie.Status != tc.wantStatus || ie.Type != tc.wantType {
				t.Fatalf("status/type: %d/%s want %d/%s (%s)", ie.Status, ie.Type, tc.wantStatus, tc.wantType, ie.Detail)
			}
			if tc.wantPiece != "" {
				if ie.Piece == nil || ie.Piece.Name != tc.wantPiece {
					t.Fatalf("problem must name piece %q, got %+v", tc.wantPiece, ie.Piece)
				}
			}
		})
	}
}

// An external tool referral without a provenance URI is a pin failure
// naming the piece (the sentinel rides with its provenance or not at all).
func TestDraftReferralCountLimit(t *testing.T) {
	makeBody := func(count int) []byte {
		entries := make([]string, 0, count)
		for i := 0; i < count; i++ {
			entries = append(entries, pieceJSON("tool", fmt.Sprintf("tool-%03d", i), validPin, "clear"))
		}
		return []byte(`{"name":"d","base":{"modelProfile":{"inline":{"provider":"Gateway","model":"claude-x"}},"instructions":{"inline":"x"},"tools":[` + strings.Join(entries, ",") + `]}}`)
	}
	if _, err := parseDraftInput(makeBody(MaxReferrals)); err != nil {
		t.Fatalf("at-limit referrals rejected: %v", err)
	}
	_, err := parseDraftInput(makeBody(MaxReferrals + 1))
	ie, ok := err.(*inputError)
	if !ok || ie.Status != 400 || ie.Type != "invalid-input" || !strings.Contains(ie.Detail, fmt.Sprintf("%d", MaxReferrals)) {
		t.Fatalf("want 400 invalid-input naming the %d referral cap, got %v", MaxReferrals, err)
	}
}

func TestExternalToolRequiresProvenance(t *testing.T) {
	body := `{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"},"tools":[{"kind":"tool","name":"k","digest":"sha256:external","resolved_at":"2026-11-17T10:12:00Z","policy_state":"clear"}]}}`
	_, err := parseDraftInput([]byte(body))
	ie, ok := err.(*inputError)
	if !ok || ie.Status != 422 || ie.Piece == nil || ie.Piece.Name != "k" {
		t.Fatalf("want pin-invalid naming k, got %v", err)
	}
}

// The draft state machine keys on piece policy states: all-clear
// compositions are ready, any pending piece keeps the draft state.
func TestDraftStatusFollowsPolicyStates(t *testing.T) {
	clear := []byte(`{"name":"d","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"},"skills":[` + pieceJSON("skill", "skill-one", validPin, "clear") + `]}}`)
	in, err := parseDraftInput(clear)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !in.allClear() {
		t.Fatal("all-clear composition not detected")
	}
	pending := strings.Replace(string(clear), `"policy_state":"clear"`, `"policy_state":"pending"`, 1)
	in, err = parseDraftInput([]byte(pending))
	if err != nil {
		t.Fatalf("parse pending: %v", err)
	}
	if in.allClear() {
		t.Fatal("pending piece treated as clear")
	}
}

// The canonical body carries schemaVersion, name, base, values, and the
// assembled pieces in list order.
func TestBuildRevisionBodyShape(t *testing.T) {
	body := `{"name":"sre-triage","base":{"modelProfile":{"ref":{"kind":"prompt","name":"profile","digest":"` + validPin + `"}},"instructions":{"inline":"x"},"tools":[` + pieceJSON("mcp", "mcp-one", validPin, "clear") + `]},"values":{"logLevel":"plain:info"}}`
	in, err := parseDraftInput([]byte(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	canonical, err := buildRevisionBody(in)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(canonical, &doc) != nil {
		t.Fatalf("canonical body not an object: %s", canonical)
	}
	for _, member := range []string{"schemaVersion", "name", "base", "values", "pieces"} {
		if _, ok := doc[member]; !ok {
			t.Fatalf("member %s missing: %s", member, canonical)
		}
	}
	if string(doc["name"]) != `"sre-triage"` {
		t.Fatalf("name: %s", doc["name"])
	}
	var pieces []map[string]any
	if json.Unmarshal(doc["pieces"], &pieces) != nil || len(pieces) != 1 || pieces[0]["kind"] != "mcp" {
		t.Fatalf("pieces: %s", doc["pieces"])
	}
}
