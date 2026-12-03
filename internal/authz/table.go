package authz

import (
	"fmt"
)

// Capabilities are the studio surface verbs. The role→capability mapping
// ships as config data; this set is the closed vocabulary a config table
// may name — an unknown name in the table is a startup error, not a
// silently-unenforced grant.
const (
	CapDraftsRead      = "drafts:read"
	CapDraftsWrite     = "drafts:write"
	CapEvalSetsRead    = "evalsets:read"
	CapEvalSetsWrite   = "evalsets:write"
	CapRunsRead        = "runs:read"
	CapRunsWrite       = "runs:write"
	CapTranscriptsRead = "transcripts:read"
	CapWorkflowsRead   = "workflows:read"
	CapWorkflowsWrite  = "workflows:write"
	CapPublish         = "publish"
)

// ValidCapabilities is the closed set of table-loadable capabilities.
var ValidCapabilities = map[string]bool{
	CapDraftsRead:      true,
	CapDraftsWrite:     true,
	CapEvalSetsRead:    true,
	CapEvalSetsWrite:   true,
	CapRunsRead:        true,
	CapRunsWrite:       true,
	CapTranscriptsRead: true,
	CapWorkflowsRead:   true,
	CapWorkflowsWrite:  true,
	CapPublish:         true,
}

// Table is the loaded role→capability grants. Every lookup is
// deny-by-default: unknown roles, unknown capabilities, and empty grants
// all deny.
type Table struct {
	grants map[string]map[string]bool
}

// NewTable loads grants from the config shape (role → capability names).
// An unknown capability name fails the load so a typo can never widen
// access.
func NewTable(roleCaps map[string][]string) (Table, error) {
	t := Table{grants: make(map[string]map[string]bool, len(roleCaps))}
	for role, caps := range roleCaps {
		if role == "" {
			return Table{}, fmt.Errorf("authz: empty role in capability table")
		}
		set := make(map[string]bool, len(caps))
		for _, c := range caps {
			if !ValidCapabilities[c] {
				return Table{}, fmt.Errorf("authz: unknown capability %q for role %q", c, role)
			}
			set[c] = true
		}
		t.grants[role] = set
	}
	return t, nil
}

// Allows reports whether role grants capability. Unknown inputs deny.
func (t Table) Allows(role, capability string) bool {
	set, ok := t.grants[role]
	if !ok {
		return false
	}
	return set[capability]
}
