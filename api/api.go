// Package api embeds the Studio OpenAPI proposal for serving at
// /openapi.json — one source of truth for the contract and the runtime.
package api

import _ "embed"

//go:embed openapi.yaml
var specYAML []byte

// Spec returns the raw OpenAPI YAML document.
func Spec() []byte { return specYAML }
