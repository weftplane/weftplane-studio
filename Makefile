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
	@rendered="$$(helm template studio $(CHART) --set database.existingSecret=studio-db)" && \
	  printf '%s\n' "$$rendered" | grep -A6 'weftplane.io/sandbox: "true"' | grep -q 'port: 8080' || \
	  { echo "FAIL: sandbox namespace egress peer on TCP 8080 missing"; exit 1; }
	@echo "chart template OK"

run: ## Run studio-api locally (dev posture; requires STUDIO_DATABASE_URL).
	STUDIO_DATABASE_URL="$${STUDIO_DATABASE_URL:?set STUDIO_DATABASE_URL}" \
	STUDIO_CORE_URL="$${STUDIO_CORE_URL:-http://localhost:8080}" \
	$(GO) run $(PKG)
