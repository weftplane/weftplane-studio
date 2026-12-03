// Package gateway is the studio-side client for the per-run lease
// exchanges (run lease wp:sbx:{runId}, judge lease
// wp:studio:{workspaceId}), the lease cache that keeps the exchange
// count at §5.5's bound, the §4.4 budget clamp, and the infer client
// the llm-judge grader consumes. Leases are studio/capability tokens —
// never model-provider keys (D10) — and no method here can carry one.
package gateway
