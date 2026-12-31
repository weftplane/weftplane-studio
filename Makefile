GO    ?= go
PKG   := ./cmd/studio-api
BIN   := bin/studio-api
CHART := chart/weftplane-studio

.PHONY: build test fmt fmt-check vet lint chart-template run

build: ## Build the studio-api binary into bin/.
	$(GO) build -o $(BIN) $(PKG)

test: ## Run unit tests.
	$(GO) test ./...

fmt: ## Format all Go files.
	$(GO) fmt ./...

fmt-check: ## Fail if any file needs gofmt.
	@unformatted="$$(gofmt -l .)" && \
	if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi

vet: ## Run go vet.
	$(GO) vet ./...

lint: fmt-check vet ## CI parity: gofmt check + vet.
	$(GO) build ./...

# Helm coalesces an empty map ({}) onto chart defaults, so {} cannot empty a
# defaulted pod-label map; nulling the default key exercises the empty-map guard.
chart-template: ## Render the chart as a smoke test (dev + strict postures + assertions).
	helm template studio $(CHART) --set database.existingSecret=studio-db >/dev/null
	@helm template studio $(CHART) \
	  --set tls.existingSecret=studio-tls \
	  --set database.existingSecret=studio-db \
	  --set core.url=http://weftplane-core:8081 \
	  --set core.servicePrincipal.existingSecret=studio-sp >/dev/null || \
	  { echo "FAIL: strict posture (TLS+DB+core+principal) must render"; exit 1; }
	@helm template studio $(CHART) --set tls.existingSecret=studio-tls --set database.existingSecret=studio-db | grep -q 'name: STUDIO_TLS_CERT' || \
	  { echo "FAIL: TLS env not rendered"; exit 1; }
	@helm template studio $(CHART) --set database.existingSecret=studio-db --set core.servicePrincipal.existingSecret=studio-sp | grep -q 'name: STUDIO_SERVICE_PRINCIPAL' || \
	  { echo "FAIL: service principal secretKeyRef not rendered"; exit 1; }
	@helm template studio $(CHART) --set database.existingSecret=studio-db | grep -Eq '(^|[[:space:]])kind: (Role|RoleBinding|ClusterRole|ClusterRoleBinding)$$' && \
	  { echo "FAIL: studio SA must carry no RBAC rules"; exit 1; } || true
	@helm template studio $(CHART) --set database.existingSecret=studio-db | grep -q 'weftplane.io/studio: "true"' || \
	  { echo "FAIL: weftplane.io/studio pod label missing"; exit 1; }
	@helm template studio $(CHART) --namespace studio --set database.existingSecret=studio-db \
	  --set 'networkPolicy.platformNamespaces[0]=weftplane-system' \
	  | grep -q 'kubernetes.io/metadata.name: "weftplane-system"' || \
	  { echo "FAIL: platformNamespaces namespaceSelector missing"; exit 1; }
	@helm template studio $(CHART) --namespace studio --set database.existingSecret=studio-db \
	  --set 'networkPolicy.platformNamespaces[0]=weftplane-system' \
	  | grep -q 'kubernetes.io/metadata.name: "studio"' || \
	  { echo "FAIL: release namespace missing from platform egress peers"; exit 1; }
	@rendered="$$(helm template studio $(CHART) --namespace studio --set database.existingSecret=studio-db \
	  --set 'networkPolicy.platformNamespaces[0]=platform-a' \
	  --set 'networkPolicy.platformNamespaces[1]=weftplane-system' \
	  --set 'networkPolicy.platformNamespaces[2]=platform-b' \
	  --set 'networkPolicy.platformNamespaces[3]=platform-a')" && \
	  count="$$(printf '%s\n' "$$rendered" | grep -c 'kubernetes.io/metadata.name: "platform-a"')" && \
	  [ "$$count" -eq 3 ] || \
	  { echo "FAIL: duplicate platformNamespaces must render one peer per namespace (platform-a x$$count)"; exit 1; }
	@rendered="$$(helm template studio $(CHART) --namespace studio --set database.existingSecret=studio-db \
	  --set 'networkPolicy.platformNamespaces[0]=weftplane-system')" && \
	  for label in weftplane-core weftplane-gateway weftplane-lens; do \
	    printf '%s\n' "$$rendered" | grep -A3 'kubernetes.io/metadata.name: "studio"' \
	      | grep -q "app.kubernetes.io/name: $$label" || \
	      { echo "FAIL: default platform egress peer for $$label missing in release namespace"; exit 1; }; \
	    printf '%s\n' "$$rendered" | grep -A3 'kubernetes.io/metadata.name: "weftplane-system"' \
	      | grep -q "app.kubernetes.io/name: $$label" || \
	      { echo "FAIL: default platform egress peer for $$label missing in platformNamespaces"; exit 1; }; \
	  done
	@rendered="$$(helm template studio $(CHART) --namespace studio --set database.existingSecret=studio-db \
	  --set 'networkPolicy.platformNamespaces[0]=weftplane-system' \
	  --set-json 'networkPolicy.corePodLabels={"app.kubernetes.io/name":"core"}' \
	  --set-json 'networkPolicy.gatewayPodLabels={"app.kubernetes.io/name":"gateway"}' \
	  --set-json 'networkPolicy.lensPodLabels={"app.kubernetes.io/name":"lens"}')" && \
	  for label in core gateway lens; do \
	    printf '%s\n' "$$rendered" | grep -A3 'kubernetes.io/metadata.name: "weftplane-system"' \
	      | grep -q "app.kubernetes.io/name: $$label" || \
	      { echo "FAIL: umbrella alias pod label $$label missing from egress peers"; exit 1; }; \
	  done && \
	  ! printf '%s\n' "$$rendered" | grep -Eq 'app.kubernetes.io/name: weftplane-(core|gateway|lens)' || \
	  { echo "FAIL: umbrella alias override render must not keep default weftplane-* pod labels"; exit 1; }
	@for field in corePodLabels gatewayPodLabels lensPodLabels; do \
	  if out="$$(helm template studio $(CHART) --set database.existingSecret=studio-db \
	    --set-json "networkPolicy.$$field=null" 2>&1)"; then \
	    echo "FAIL: missing networkPolicy.$$field must fail render"; exit 1; fi; \
	  printf '%s\n' "$$out" | grep -q "networkPolicy.$$field must be a map" || \
	    { echo "FAIL: missing networkPolicy.$$field rejection must name the field"; exit 1; }; \
	done
	@for field in corePodLabels gatewayPodLabels lensPodLabels; do \
	  if out="$$(helm template studio $(CHART) --skip-schema-validation --set database.existingSecret=studio-db \
	    --set-json "networkPolicy.$$field={\"app.kubernetes.io/name\":null}" 2>&1)"; then \
	    echo "FAIL: empty networkPolicy.$$field must fail render"; exit 1; fi; \
	  printf '%s\n' "$$out" | grep -q "networkPolicy.$$field must not be empty" || \
	    { echo "FAIL: empty networkPolicy.$$field rejection must fail closed"; exit 1; }; \
	done
	@for field in corePodLabels gatewayPodLabels lensPodLabels; do \
	  if out="$$(helm template studio $(CHART) --skip-schema-validation --set database.existingSecret=studio-db \
	    --set-json "networkPolicy.$$field=[]" 2>&1)"; then \
	    echo "FAIL: non-map networkPolicy.$$field must fail render"; exit 1; fi; \
	  printf '%s\n' "$$out" | grep -q "networkPolicy.$$field must be a map" || \
	    { echo "FAIL: non-map networkPolicy.$$field rejection must name the field"; exit 1; }; \
	done
	@if out="$$(helm template studio $(CHART) --set database.existingSecret=studio-db \
	  --set-json 'networkPolicy.corePodLabels={"app.kubernetes.io/name":""}' 2>&1)"; then \
	  echo "FAIL: empty pod label value must fail render"; exit 1; fi; \
	  printf '%s\n' "$$out" | grep -q 'non-empty string' || \
	    { echo "FAIL: empty pod label value rejection must fail closed"; exit 1; }
	@if helm template studio $(CHART) --set database.existingSecret=studio-db \
	  --set-json 'networkPolicy.gatewayPodLabels=[]' >/dev/null 2>&1; then \
	  echo "FAIL: non-map pod label map must be rejected by schema"; exit 1; fi
	@rendered="$$(helm template studio $(CHART) --set database.existingSecret=studio-db)" && \
	  printf '%s\n' "$$rendered" | grep -A6 'weftplane.io/sandbox: "true"' | grep -q 'port: 8080' || \
	  { echo "FAIL: sandbox namespace egress peer on TCP 8080 missing"; exit 1; }
	@rendered="$$(helm template studio $(CHART) --set database.existingSecret=studio-db)" && \
	  ! printf '%s\n' "$$rendered" | grep -q 'ipBlock' || \
	  { echo "FAIL: default render must omit fail-closed CIDR ipBlock rules"; exit 1; }
	@rendered="$$(helm template studio $(CHART) --set database.existingSecret=studio-db \
	  --set networkPolicy.databaseCIDR=10.0.0.0/8 --set networkPolicy.probeCIDR=10.128.0.0/16)" && \
	  printf '%s\n' "$$rendered" | grep -q 'cidr: "10.0.0.0/8"' && \
	  printf '%s\n' "$$rendered" | grep -q 'cidr: "10.128.0.0/16"' || \
	  { echo "FAIL: explicit databaseCIDR/probeCIDR must render ipBlock rules"; exit 1; }
	@rendered="$$(helm template studio $(CHART) --set database.existingSecret=studio-db \
	  --set 'networkPolicy.databaseCIDRs[0]=fd00:10::/32' \
	  --set networkPolicy.probeCIDR=2001:db8::/64)" && \
	  printf '%s\n' "$$rendered" | grep -q 'cidr: "fd00:10::/32"' && \
	  printf '%s\n' "$$rendered" | grep -q 'cidr: "2001:db8::/64"' || \
	  { echo "FAIL: explicit IPv6 databaseCIDRs/probeCIDR must render ipBlock rules"; exit 1; }
	@for cidr in foo/bar 10.0.0.0/33 10.0.0.256/24 10.0.0/24 010.0.0.0/8 10.0.0.0/00 10.0.0.0/8/24; do \
	  if helm template studio $(CHART) --set database.existingSecret=studio-db \
	    --set-string "networkPolicy.databaseCIDR=$$cidr" >/dev/null 2>&1; then \
	    echo "FAIL: malformed databaseCIDR '$$cidr' must fail render"; exit 1; fi; \
	done
	@for cidr in foo/bar 10.0.0.0/33 2001:db8::/129 1:2:3:4:5:6:7/64 \
	  1:2:3:4:5:6:7:8::/64 1::2::3/64 'fe80::1%eth0/64' '10.0.0.0/8 x'; do \
	  if helm template studio $(CHART) --set database.existingSecret=studio-db \
	    --set-string "networkPolicy.probeCIDR=$$cidr" >/dev/null 2>&1; then \
	    echo "FAIL: malformed probeCIDR '$$cidr' must fail render"; exit 1; fi; \
	done
	@if helm template studio $(CHART) --set database.existingSecret=studio-db \
	  --set 'networkPolicy.databaseCIDRs[0]=10.0.0.0/33' >/dev/null 2>&1; then \
	  echo "FAIL: malformed databaseCIDRs item must fail render"; exit 1; fi
	@for setarg in networkPolicy.databaseCIDR=0.0.0.0/0 networkPolicy.databaseCIDR=10.0.0.0/0 \
	  networkPolicy.databaseCIDR=::/0; do \
	  if out="$$(helm template studio $(CHART) --set database.existingSecret=studio-db \
	    --set "$$setarg" 2>&1)"; then \
	    echo "FAIL: catch-all databaseCIDR ($$setarg) without databaseAllowAny must fail render"; exit 1; fi; \
	  printf '%s\n' "$$out" | grep -q 'networkPolicy.databaseAllowAny' || \
	    { echo "FAIL: catch-all databaseCIDR rejection must name networkPolicy.databaseAllowAny"; exit 1; }; \
	done
	@if out="$$(helm template studio $(CHART) --set database.existingSecret=studio-db \
	  --set 'networkPolicy.databaseCIDRs[0]=10.0.0.0/0' 2>&1)"; then \
	  echo "FAIL: catch-all databaseCIDRs item without databaseAllowAny must fail render"; exit 1; fi; \
	  printf '%s\n' "$$out" | grep -q 'networkPolicy.databaseAllowAny' || \
	  { echo "FAIL: catch-all databaseCIDRs rejection must name networkPolicy.databaseAllowAny"; exit 1; }
	@rendered="$$(helm template studio $(CHART) --set database.existingSecret=studio-db \
	  --set networkPolicy.databaseCIDR=0.0.0.0/0 --set networkPolicy.databaseAllowAny=true)" && \
	  printf '%s\n' "$$rendered" | grep -q 'cidr: "0.0.0.0/0"' || \
	  { echo "FAIL: catch-all databaseCIDR with databaseAllowAny=true must render"; exit 1; }
	@rendered="$$(helm template studio $(CHART) --set database.existingSecret=studio-db \
	  --set 'networkPolicy.databaseCIDRs[0]=::/0' --set networkPolicy.databaseAllowAny=true)" && \
	  printf '%s\n' "$$rendered" | grep -q 'cidr: "::/0"' || \
	  { echo "FAIL: catch-all databaseCIDRs item with databaseAllowAny=true must render"; exit 1; }
	@for cidr in 0.0.0.0/0 ::/0; do \
	  if out="$$(helm template studio $(CHART) --set database.existingSecret=studio-db \
	    --set-string "networkPolicy.probeCIDR=$$cidr" 2>&1)"; then \
	    echo "FAIL: catch-all probeCIDR ($$cidr) without probeAllowAny must fail render"; exit 1; fi; \
	  printf '%s\n' "$$out" | grep -q 'networkPolicy.probeAllowAny' || \
	    { echo "FAIL: catch-all probeCIDR rejection must name networkPolicy.probeAllowAny"; exit 1; }; \
	done
	@for cidr in 0.0.0.0/0 ::/0; do \
	  rendered="$$(helm template studio $(CHART) --set database.existingSecret=studio-db \
	    --set-string "networkPolicy.probeCIDR=$$cidr" --set networkPolicy.probeAllowAny=true)" && \
	  printf '%s\n' "$$rendered" | grep -q "cidr: \"$$cidr\"" || \
	    { echo "FAIL: catch-all probeCIDR ($$cidr) with probeAllowAny=true must render"; exit 1; }; \
	done
	@for flag in networkPolicy.databaseAllowAny networkPolicy.probeAllowAny; do \
	  if helm template studio $(CHART) --set database.existingSecret=studio-db \
	    --set-string "$$flag=true" --skip-schema-validation >/dev/null 2>&1; then \
	    echo "FAIL: string $$flag must fail template boolean type check"; exit 1; fi; \
	done
	@if helm template studio $(CHART) --set database.existingSecret=studio-db \
	  --set networkPolicy.databaseCIDRs=notalist --skip-schema-validation >/dev/null 2>&1; then \
	  echo "FAIL: non-list databaseCIDRs must fail render"; exit 1; fi
	@digest="sha256:$$(printf 'a%.0s' $$(seq 1 64))" && \
	  rendered="$$(helm template studio $(CHART) --set database.existingSecret=studio-db --set image.digest="$$digest")" && \
	  printf '%s\n' "$$rendered" | grep -q "image: \"ghcr.io/weftplane/weftplane-studio@$$digest\"" || \
	  { echo "FAIL: image.digest must render repository@digest"; exit 1; }
	@if helm template studio $(CHART) --set database.existingSecret=studio-db \
	  --set image.digest=not-a-digest >/dev/null 2>&1; then \
	  echo "FAIL: malformed image.digest must fail render"; exit 1; fi
	@echo "chart template OK"

run: ## Run studio-api locally (dev posture; requires STUDIO_DATABASE_URL).
	STUDIO_DATABASE_URL="$${STUDIO_DATABASE_URL:?set STUDIO_DATABASE_URL}" \
	STUDIO_CORE_URL="$${STUDIO_CORE_URL:-http://localhost:8080}" \
	$(GO) run $(PKG)
