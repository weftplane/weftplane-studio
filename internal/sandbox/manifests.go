package sandbox

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// The §5.7 reference manifests: the security-relevant subset the
// Operator provisions inside wp-sbx-{runId}. These are documents, not
// API calls — studio renders them for Core's writer exactly as it does
// the CR itself (D-13).

// The selectors of the §5.7 allowlist. No IP blocks, no DNS wildcards:
// the two sanctioned egress destinations are platform services with
// their own authn, and sandbox ingress selects Studio pods by label.
const (
	selectorGateway    = "weftplane.io/gateway"
	selectorLensIngest = "weftplane.io/lens-ingest"
	selectorStudio     = "weftplane.io/studio"

	networkPolicyAPIVersion = "networking.k8s.io/v1"
	networkPolicyKind       = "NetworkPolicy"
	networkPolicyName       = "egress-allowlist"

	quotaAPIVersion = "v1"
	quotaKind       = "ResourceQuota"
	quotaName       = "quota"
)

type podSelector struct {
	MatchLabels map[string]string `json:"matchLabels,omitempty"`
}

type networkPolicyPeer struct {
	NamespaceSelector *podSelector `json:"namespaceSelector,omitempty"`
	PodSelector       *podSelector `json:"podSelector,omitempty"`
}

type networkPolicyEgressRule struct {
	To []networkPolicyPeer `json:"to"`
}

type networkPolicyIngressRule struct {
	From []networkPolicyPeer `json:"from"`
}

type networkPolicySpec struct {
	PodSelector podSelector                `json:"podSelector"`
	PolicyTypes []string                   `json:"policyTypes"`
	Egress      []networkPolicyEgressRule  `json:"egress,omitempty"`
	Ingress     []networkPolicyIngressRule `json:"ingress,omitempty"`
}

type NetworkPolicy struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Metadata   ObjectMeta        `json:"metadata"`
	Spec       networkPolicySpec `json:"spec"`
}

type resourceQuotaSpec struct {
	Hard map[string]string `json:"hard"`
}

type ResourceQuota struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Metadata   ObjectMeta        `json:"metadata"`
	Spec       resourceQuotaSpec `json:"spec"`
}

// NamespaceManifests renders the §5.7 documents for the run's sandbox
// namespace: the egress-allowlist NetworkPolicy (lens egress only when
// telemetry.ingest — §5.3) and the ResourceQuota derived from the CR's
// resource inputs. The returned slice is ordered and marshal-stable.
func NamespaceManifests(runID, workspace string, res Resources, telemetryIngest bool) ([]json.RawMessage, error) {
	ns, err := NamespaceName(runID)
	if err != nil {
		return nil, err
	}
	if !res.complete() {
		return nil, ErrInvalidResources
	}
	egress := []networkPolicyEgressRule{
		{To: []networkPolicyPeer{{NamespaceSelector: &podSelector{MatchLabels: map[string]string{selectorGateway: "true"}}}}},
	}
	if telemetryIngest {
		egress = append(egress, networkPolicyEgressRule{
			To: []networkPolicyPeer{{NamespaceSelector: &podSelector{MatchLabels: map[string]string{selectorLensIngest: "true"}}}},
		})
	}
	np := NetworkPolicy{
		APIVersion: networkPolicyAPIVersion,
		Kind:       networkPolicyKind,
		Metadata:   ObjectMeta{Name: networkPolicyName, Namespace: ns},
		Spec: networkPolicySpec{
			PodSelector: podSelector{},
			PolicyTypes: []string{"Egress", "Ingress"},
			Egress:      egress,
			Ingress: []networkPolicyIngressRule{
				{From: []networkPolicyPeer{{
					NamespaceSelector: &podSelector{},
					PodSelector:       &podSelector{MatchLabels: map[string]string{selectorStudio: "true"}},
				}}},
			},
		},
	}
	rq := ResourceQuota{
		APIVersion: quotaAPIVersion,
		Kind:       quotaKind,
		Metadata:   ObjectMeta{Name: quotaName, Namespace: ns},
		Spec: resourceQuotaSpec{Hard: map[string]string{
			"pods":            fmt.Sprintf("%d", res.Pods),
			"requests.cpu":    res.CPU,
			"requests.memory": res.Memory,
			"limits.cpu":      res.CPU,
			"limits.memory":   res.Memory,
		}},
	}
	npDoc, err := marshalDoc(np)
	if err != nil {
		return nil, err
	}
	rqDoc, err := marshalDoc(rq)
	if err != nil {
		return nil, err
	}
	return []json.RawMessage{npDoc, rqDoc}, nil
}

// marshalDoc renders one manifest with HTML escaping off, for the same
// byte-fidelity reason as SandboxRun.Document.
func marshalDoc(v any) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return json.RawMessage(bytes.TrimRight(buf.Bytes(), "\n")), nil
}
