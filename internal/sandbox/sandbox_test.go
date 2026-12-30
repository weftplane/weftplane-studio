package sandbox

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var testRunID = "0198f3ac-2b7c-7111-8111-3ac2b7c11e11"

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func validInput() Input {
	def := []byte(`{"name":"sre-assistant","model":{"name":"claude-haiku-5-5"}}`)
	return Input{
		RunID:            testRunID,
		Workspace:        "acme",
		DefinitionDigest: digestOf(def),
		Definition:       def,
		TTL:              2 * time.Hour,
	}
}

func TestComposeValidCR(t *testing.T) {
	cr, err := Compose(validInput())
	if err != nil {
		t.Fatalf("Compose: %v", err)
	}
	if cr.APIVersion != APIVersion || cr.Kind != Kind {
		t.Fatalf("group/kind: %s %s", cr.APIVersion, cr.Kind)
	}
	if cr.Metadata.Name != "sbx-"+testRunID {
		t.Fatalf("CR name %q", cr.Metadata.Name)
	}
	// Core's allowlist refuses a client-supplied metadata.namespace: the
	// document must be namespace-free (Core files the CR itself).
	if cr.Metadata.Namespace != "" {
		t.Fatalf("CR namespace %q, want empty", cr.Metadata.Namespace)
	}
	if cr.Metadata.Annotations[AnnotationSandbox] != AnnotationSandboxTrue {
		t.Fatalf("missing sandbox annotation")
	}
	if len(cr.Metadata.Annotations) != 1 {
		t.Fatalf("annotations without release digest: %+v", cr.Metadata.Annotations)
	}
	if cr.Spec.GatewayLease.SecretName != "wp-sbx-"+testRunID+"-lease" {
		t.Fatalf("lease secret %q", cr.Spec.GatewayLease.SecretName)
	}
	if cr.Spec.TTL != "2h0m0s" {
		t.Fatalf("ttl %q", cr.Spec.TTL)
	}
	if cr.Spec.EgressProfile != EgressGateway {
		t.Fatalf("egress profile %q", cr.Spec.EgressProfile)
	}
	if cr.Spec.Resources != DefaultResources() {
		t.Fatalf("resources not defaulted: %+v", cr.Spec.Resources)
	}
}

func TestComposeReleaseDigestAnnotation(t *testing.T) {
	in := validInput()
	release := "sha256:" + strings.Repeat("a1", 32)
	in.ReleaseDigest = release
	cr, err := Compose(in)
	if err != nil {
		t.Fatalf("Compose: %v", err)
	}
	if got := cr.Metadata.Annotations[AnnotationReleaseDigest]; got != release {
		t.Fatalf("release digest annotation = %q, want %q", got, release)
	}
	if got := cr.Metadata.Annotations[AnnotationSandbox]; got != AnnotationSandboxTrue {
		t.Fatalf("sandbox annotation = %q, want %q", got, AnnotationSandboxTrue)
	}
	doc, err := cr.Document()
	if err != nil {
		t.Fatalf("Document: %v", err)
	}
	if !strings.Contains(string(doc), `"weftplane.release.digest":"`+release+`"`) {
		t.Fatalf("release digest annotation missing from document: %s", doc)
	}
}

func TestComposeReleaseDigestValidation(t *testing.T) {
	for _, bad := range []string{
		"not-a-digest",
		"sha256:abc",
		"sha256:" + strings.Repeat("A", 64),
		"sha512:" + strings.Repeat("a", 64),
	} {
		in := validInput()
		in.ReleaseDigest = bad
		_, err := Compose(in)
		if err == nil || !strings.Contains(err.Error(), ErrInvalidReleaseDigest.Error()) {
			t.Fatalf("invalid release digest %q accepted: %v", bad, err)
		}
	}
}

func TestComposeDocumentEmbedsDefinitionByteExact(t *testing.T) {
	def := []byte(`{"prompt":"score < 1 & compare","nested":{"b":1,"a":2}}`)
	in := validInput()
	in.Definition = def
	in.DefinitionDigest = digestOf(def)
	doc, err := ComposeDocument(in)
	if err != nil {
		t.Fatalf("ComposeDocument: %v", err)
	}
	if !strings.Contains(string(doc), string(def)) {
		t.Fatalf("definition not embedded byte-exact: %s", doc)
	}
}

func TestCompose256KiBBoundary(t *testing.T) {
	// A valid flat JSON string body of exactly the limit: {"k":"<fill>"}.
	prefix, suffix := []byte(`{"k":"`), []byte(`"}`)
	fill := strings.Repeat("a", MaxDefinitionBytes-len(prefix)-len(suffix))
	def := append(append([]byte{}, prefix...), fill...)
	def = append(def, suffix...)
	if len(def) != MaxDefinitionBytes {
		t.Fatalf("fixture length %d", len(def))
	}
	in := validInput()
	in.Definition = def
	in.DefinitionDigest = digestOf(def)
	if _, err := Compose(in); err != nil {
		t.Fatalf("at-limit definition rejected: %v", err)
	}
	in.Definition = append(def, 'x')
	in.DefinitionDigest = digestOf(in.Definition)
	_, err := Compose(in)
	if err == nil || !strings.Contains(err.Error(), ErrDefinitionTooLarge.Error()) {
		t.Fatalf("over-limit definition accepted: %v", err)
	}
}

func TestComposeHashVerification(t *testing.T) {
	in := validInput()
	in.DefinitionDigest = "sha256:" + strings.Repeat("0", 64)
	_, err := Compose(in)
	if err == nil || !strings.Contains(err.Error(), ErrDigestMismatch.Error()) {
		t.Fatalf("digest mismatch accepted: %v", err)
	}
	in.DefinitionDigest = "notadigest"
	_, err = Compose(in)
	if err == nil || !strings.Contains(err.Error(), ErrInvalidDigest.Error()) {
		t.Fatalf("bad digest shape accepted: %v", err)
	}
}

func TestComposeHashDeterminism(t *testing.T) {
	in := validInput()
	a, err := ComposeDocument(in)
	if err != nil {
		t.Fatalf("first compose: %v", err)
	}
	b, err := ComposeDocument(in)
	if err != nil {
		t.Fatalf("second compose: %v", err)
	}
	if string(a) != string(b) {
		t.Fatalf("compose is not deterministic")
	}
	var cr SandboxRun
	if err := json.Unmarshal(b, &cr); err != nil {
		t.Fatalf("document is not valid JSON: %v", err)
	}
	if cr.Spec.DefinitionDigest != in.DefinitionDigest {
		t.Fatalf("digest not embedded")
	}
}

func TestComposeTTLBounds(t *testing.T) {
	in := validInput()
	in.TTL = 0
	if _, err := Compose(in); err == nil {
		t.Fatalf("zero ttl accepted")
	}
	in.TTL = MaxTTL
	if _, err := Compose(in); err != nil {
		t.Fatalf("max ttl rejected: %v", err)
	}
	in.TTL = MaxTTL + time.Nanosecond
	if _, err := Compose(in); err == nil {
		t.Fatalf("over-max ttl accepted")
	}
}

func TestComposeEgressTelemetryConsistency(t *testing.T) {
	in := validInput()
	in.TelemetryIngest = true
	cr, err := Compose(in)
	if err != nil {
		t.Fatalf("lens default: %v", err)
	}
	if cr.Spec.EgressProfile != EgressGatewayLens {
		t.Fatalf("ingest without lens profile: %q", cr.Spec.EgressProfile)
	}
	in.EgressProfile = EgressGateway
	if _, err := Compose(in); err == nil {
		t.Fatalf("ingest with gateway-only profile accepted")
	}
	in.EgressProfile = EgressGatewayLens
	in.TelemetryIngest = false
	if _, err := Compose(in); err == nil {
		t.Fatalf("lens profile without ingest accepted")
	}
}

func TestNameHelpers(t *testing.T) {
	ns, err := NamespaceName(testRunID)
	if err != nil || ns != "wp-sbx-"+testRunID {
		t.Fatalf("namespace name %q err %v", ns, err)
	}
	if _, err := IngestSecretName(testRunID); err != nil {
		t.Fatalf("ingest secret: %v", err)
	}
	long := strings.Repeat("a", 64)
	if _, err := NamespaceName(long); err == nil {
		t.Fatalf("over-long run id accepted")
	}
	if _, err := NamespaceName("Bad_ID"); err == nil {
		t.Fatalf("non-DNS run id accepted")
	}
}

func TestNamespaceLabels(t *testing.T) {
	labels, err := NamespaceLabels("acme", testRunID)
	if err != nil {
		t.Fatalf("labels: %v", err)
	}
	if labels[LabelSandbox] != "true" || labels[LabelWorkspace] != "acme" || labels[LabelRunID] != testRunID {
		t.Fatalf("labels %+v", labels)
	}
	if _, err := NamespaceLabels("bad workspace", testRunID); err == nil {
		t.Fatalf("invalid label value accepted")
	}
}

func TestNamespaceManifests(t *testing.T) {
	docs, err := NamespaceManifests(testRunID, "acme", DefaultResources(), true)
	if err != nil {
		t.Fatalf("manifests: %v", err)
	}
	if len(docs) != 2 {
		t.Fatalf("got %d manifests", len(docs))
	}
	np := string(docs[0])
	for _, want := range []string{
		`"kind":"NetworkPolicy"`,
		`"name":"egress-allowlist"`,
		`"namespace":"wp-sbx-` + testRunID + `"`,
		`weftplane.io/gateway":"true"`,
		`weftplane.io/lens-ingest":"true"`,
		`weftplane.io/studio":"true"`,
		`"namespaceSelector":{}`,
		`"podSelector":{"matchLabels":{"weftplane.io/studio":"true"}}`,
		`"policyTypes":["Egress","Ingress"]`,
	} {
		if !strings.Contains(np, want) {
			t.Fatalf("network policy missing %s: %s", want, np)
		}
	}
	rq := string(docs[1])
	for _, want := range []string{
		`"kind":"ResourceQuota"`,
		`"name":"quota"`,
		`"pods":"10"`,
		`"requests.cpu":"4"`,
		`"requests.memory":"8Gi"`,
		`"limits.cpu":"4"`,
		`"limits.memory":"8Gi"`,
	} {
		if !strings.Contains(rq, want) {
			t.Fatalf("resource quota missing %s: %s", want, rq)
		}
	}
}

func TestNamespaceManifestsOmitLensWithoutIngest(t *testing.T) {
	docs, err := NamespaceManifests(testRunID, "acme", DefaultResources(), false)
	if err != nil {
		t.Fatalf("manifests: %v", err)
	}
	if strings.Contains(string(docs[0]), "lens-ingest") {
		t.Fatalf("lens egress present without telemetry ingest")
	}
}

func TestComposeBudgetPopulated(t *testing.T) {
	in := validInput()
	in.Budget = Budget{TokenCap: 200000, CostCapMicros: 5000000}
	cr, err := Compose(in)
	if err != nil {
		t.Fatalf("Compose: %v", err)
	}
	if cr.Spec.Budget == nil || cr.Spec.Budget.TokenCap != 200000 || cr.Spec.Budget.CostCapMicros != 5000000 {
		t.Fatalf("budget not populated: %+v", cr.Spec.Budget)
	}
	doc, err := cr.Document()
	if err != nil {
		t.Fatalf("Document: %v", err)
	}
	if !strings.Contains(string(doc), `"budget":{"tokenCap":200000,"costCapMicros":5000000}`) {
		t.Fatalf("budget not embedded: %s", doc)
	}
}

func TestComposeBudgetOmittedOnZero(t *testing.T) {
	cr, err := Compose(validInput())
	if err != nil {
		t.Fatalf("Compose: %v", err)
	}
	if cr.Spec.Budget != nil {
		t.Fatalf("zero budget populated: %+v", cr.Spec.Budget)
	}
	doc, err := cr.Document()
	if err != nil {
		t.Fatalf("Document: %v", err)
	}
	if strings.Contains(string(doc), "budget") {
		t.Fatalf("budget present in document: %s", doc)
	}
}

func TestComposeBudgetNegativeRefused(t *testing.T) {
	in := validInput()
	in.Budget = Budget{TokenCap: -1}
	_, err := Compose(in)
	if err == nil || !strings.Contains(err.Error(), ErrInvalidBudget.Error()) {
		t.Fatalf("negative tokenCap accepted: %v", err)
	}
	in.Budget = Budget{CostCapMicros: -1}
	_, err = Compose(in)
	if err == nil || !strings.Contains(err.Error(), ErrInvalidBudget.Error()) {
		t.Fatalf("negative costCapMicros accepted: %v", err)
	}
}
