// Package coreclient is the D-13 Core REST client: piece resolution
// with the gate-policy pre-check (it implements composition.PolicyChecker
// exactly) and the catalog relay (it implements composition's
// CatalogSource seam).
//
// Every call authenticates as the sa/studio service principal over
// C1's REST surface — never the Kubernetes API, never a kubeconfig
// (D-13). The credential is secret-sourced and never logged.
// whoami/introspection is authz.Introspector's surface and is
// deliberately not duplicated here. Artifact types map from studio's
// referral kinds: subAgent resolves against the Registry's agent type,
// and kind=tool has no registry presence at all (tools are
// capabilities — design-registry.md §5.8.6).
package coreclient
