// Package workflows implements the AgentWorkflow authoring surface:
// storage with the draft revision discipline, and the write-time
// validation suite of the error catalog (design-studio §6.6). There is
// no execution surface — a stored workflow is an inert, validated
// document that a post-GA controller could interpret.
package workflows // import "github.com/weftplane/weftplane-studio/internal/workflows"
