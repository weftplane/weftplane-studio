package authz

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/weftplane/weftplane-studio/internal/config"
)

const roleTestWorkspace = "11111111-1111-7111-8111-111111111111"

func roleTestTable(t *testing.T) Table {
	t.Helper()
	var caps map[string][]string
	if err := json.Unmarshal([]byte(config.DefaultRoleCapabilities), &caps); err != nil {
		t.Fatalf("default role capabilities: %v", err)
	}
	tbl, err := NewTable(caps)
	if err != nil {
		t.Fatalf("table: %v", err)
	}
	return tbl
}

func TestRoleNameShapes(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		want       string
		wantCustom bool
	}{
		{"object name admin", `{"name":"admin"}`, "admin", false},
		{"object name trimmed", `{"name":" admin "}`, "admin", false},
		{"bare string admin", `"admin"`, "admin", false},
		{"bare string trimmed", `" publisher "`, "publisher", false},
		{"custom role id", `{"customRoleId":"cr-1"}`, "viewer", true},
		{"custom role id trimmed", `{"customRoleId":" cr-1 "}`, "viewer", true},
		{"custom wins over name", `{"customRoleId":"cr-1","name":"admin"}`, "viewer", true},
		{"custom wins over name reversed", `{"name":"admin","customRoleId":"cr-1"}`, "viewer", true},
		{"empty name", `{"name":""}`, "", false},
		{"blank name", `{"name":"  "}`, "", false},
		{"null name", `{"name":null}`, "", false},
		{"empty custom role id", `{"customRoleId":""}`, "", false},
		{"empty object", `{}`, "", false},
		{"null", `null`, "", false},
		{"missing", ``, "", false},
		{"invalid", `{`, "", false},
		{"number", `42`, "", false},
		{"array", `[]`, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name, custom := roleName(json.RawMessage(tc.raw))
			if name != tc.want || custom != tc.wantCustom {
				t.Fatalf("roleName(%s) = (%q, %v), want (%q, %v)", tc.raw, name, custom, tc.want, tc.wantCustom)
			}
		})
	}
}

func TestIntrospectorRoleObjectBindings(t *testing.T) {
	ws := roleTestWorkspace
	cases := []struct {
		name        string
		body        string
		wantRole    string
		wantAllowed []string
		wantDenied  []string
	}{
		{
			name: "platform admin object",
			body: `{"principal":{"type":"user","id":"u"},"bindings":[
				{"scope":"platform","role":{"name":"admin"}}]}`,
			wantRole:    "admin",
			wantAllowed: []string{CapDraftsRead, CapDraftsWrite, CapEvalSetsWrite, CapRunsWrite, CapTranscriptsRead, CapWorkflowsRead, CapWorkflowsWrite, CapPublish},
		},
		{
			name: "workspace auditor object",
			body: `{"principal":{"type":"user","id":"u"},"bindings":[
				{"scope":"workspace","workspaceId":"` + ws + `","role":{"name":"auditor"}}]}`,
			wantRole: "auditor",
		},
		{
			name: "workspace viewer object",
			body: `{"principal":{"type":"user","id":"u"},"bindings":[
				{"scope":"workspace","workspaceId":"` + ws + `","role":{"name":"viewer"}}]}`,
			wantRole:    "viewer",
			wantAllowed: []string{CapDraftsRead, CapEvalSetsRead, CapRunsRead, CapWorkflowsRead},
			wantDenied:  []string{CapDraftsWrite, CapPublish},
		},
		{
			name: "workspace publisher object",
			body: `{"principal":{"type":"user","id":"u"},"bindings":[
				{"scope":"workspace","workspaceId":"` + ws + `","role":{"name":"publisher"}}]}`,
			wantRole:    "publisher",
			wantAllowed: []string{CapDraftsRead, CapDraftsWrite, CapPublish},
			wantDenied:  []string{},
		},
		{
			name: "workspace deployer object",
			body: `{"principal":{"type":"user","id":"u"},"bindings":[
				{"scope":"workspace","workspaceId":"` + ws + `","role":{"name":"deployer"}}]}`,
			wantRole:    "deployer",
			wantAllowed: []string{CapDraftsWrite, CapWorkflowsWrite},
			wantDenied:  []string{CapPublish},
		},
		{
			name: "bare string admin",
			body: `{"principal":{"type":"user","id":"u"},"bindings":[
				{"scope":"platform","role":"admin"}]}`,
			wantRole:    "admin",
			wantAllowed: []string{CapDraftsWrite, CapPublish},
		},
		{
			name: "workspace binding wins over platform binding",
			body: `{"principal":{"type":"user","id":"u"},"bindings":[
				{"scope":"platform","role":{"name":"admin"}},
				{"scope":"workspace","workspaceId":"` + ws + `","role":{"name":"viewer"}}]}`,
			wantRole:    "viewer",
			wantAllowed: []string{CapDraftsRead},
			wantDenied:  []string{CapDraftsWrite, CapPublish},
		},
		{
			name: "workspace binding wins regardless of order",
			body: `{"principal":{"type":"user","id":"u"},"bindings":[
				{"scope":"workspace","workspaceId":"` + ws + `","role":{"name":"publisher"}},
				{"scope":"platform","role":{"name":"admin"}}]}`,
			wantRole:    "publisher",
			wantAllowed: []string{CapPublish},
		},
		{
			name: "empty name denied",
			body: `{"principal":{"type":"user","id":"u"},"bindings":[
				{"scope":"platform","role":{"name":""}}]}`,
			wantRole: "",
		},
		{
			name: "empty object denied",
			body: `{"principal":{"type":"user","id":"u"},"bindings":[
				{"scope":"platform","role":{}}]}`,
			wantRole: "",
		},
		{
			name: "null role denied",
			body: `{"principal":{"type":"user","id":"u"},"bindings":[
				{"scope":"platform","role":null}]}`,
			wantRole: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			is := newIntrospectionServer(t, tc.body)
			i := NewIntrospector(is.srv.URL, time.Minute)
			role, err := i.Role(context.Background(), "test-token", ws)
			if err != nil {
				t.Fatalf("Role: %v", err)
			}
			if role != tc.wantRole {
				t.Fatalf("role = %q, want %q", role, tc.wantRole)
			}
			tbl := roleTestTable(t)
			if tc.wantRole == "" {
				if tbl.Allows(role, CapDraftsRead) {
					t.Fatal("empty role allowed a capability")
				}
				return
			}
			for _, cap := range tc.wantAllowed {
				if !tbl.Allows(role, cap) {
					t.Fatalf("role %q denied %q", role, cap)
				}
			}
			for _, cap := range tc.wantDenied {
				if tbl.Allows(role, cap) {
					t.Fatalf("role %q allowed %q", role, cap)
				}
			}
		})
	}
}

func TestIntrospectorCustomRoleViewerCeiling(t *testing.T) {
	ws := roleTestWorkspace
	tbl := roleTestTable(t)
	viewerCaps := map[string]bool{
		CapDraftsRead:    true,
		CapEvalSetsRead:  true,
		CapRunsRead:      true,
		CapWorkflowsRead: true,
	}
	cases := []struct {
		name     string
		roleJSON string
	}{
		{"custom role id", `{"customRoleId":"cr-1"}`},
		{"custom role id wins over admin name", `{"customRoleId":"cr-1","name":"admin"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"principal":{"type":"user","id":"u"},"bindings":[
				{"scope":"workspace","workspaceId":"` + ws + `","role":` + tc.roleJSON + `}]}`
			is := newIntrospectionServer(t, body)
			i := NewIntrospector(is.srv.URL, time.Minute)
			role, err := i.Role(context.Background(), "test-token", ws)
			if err != nil {
				t.Fatalf("Role: %v", err)
			}
			if role != "viewer" {
				t.Fatalf("role = %q, want viewer", role)
			}
			for cap := range ValidCapabilities {
				if got, want := tbl.Allows(role, cap), viewerCaps[cap]; got != want {
					t.Fatalf("viewer allows(%q) = %v, want %v", cap, got, want)
				}
			}
		})
	}
}

func TestIntrospectorResolveRealCoreWhoamiShape(t *testing.T) {
	ws := roleTestWorkspace
	body := `{
		"principal":{"type":"user","id":"018f0000-0000-7000-8000-000000000001"},
		"bindings":[
			{"id":"018f0000-0000-7000-8000-000000000010","scope":"platform",
			 "role":{"name":"admin"},
			 "subject":{"type":"user","id":"018f0000-0000-7000-8000-000000000001"},
			 "createdAt":"2026-12-30T00:00:00.000Z"},
			{"id":"018f0000-0000-7000-8000-000000000011","scope":"workspace",
			 "workspaceId":"` + ws + `","workspace":"default",
			 "role":{"name":"admin"},
			 "subject":{"type":"user","id":"018f0000-0000-7000-8000-000000000001"},
			 "createdAt":"2026-12-30T00:00:00.000Z"}
		],
		"quotas":{},
		"featureFlags":{"policyEnforced":true,"publish":true}
	}`
	is := newIntrospectionServer(t, body)
	i := NewIntrospector(is.srv.URL, time.Minute)
	ctx := context.Background()

	resolved, err := i.resolve(ctx, "test-token", ws)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if resolved != "admin" {
		t.Fatalf("resolve role = %q, want admin", resolved)
	}
	role, err := i.Role(ctx, "test-token", ws)
	if err != nil {
		t.Fatalf("Role: %v", err)
	}
	if role != "admin" {
		t.Fatalf("Role = %q, want admin", role)
	}
	tbl := roleTestTable(t)
	for _, cap := range []string{CapDraftsRead, CapDraftsWrite, CapEvalSetsWrite, CapRunsWrite, CapWorkflowsWrite, CapPublish} {
		if !tbl.Allows(role, cap) {
			t.Fatalf("admin denied %q", cap)
		}
	}
}
