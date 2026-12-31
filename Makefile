# Pinned tools are built into bin/, which git ignores. CI uses the same targets.
GOLANGCI_VERSION := v2.16.0
PROMETHEUS_IMAGE := docker.io/prom/prometheus:v3.16.0
HELM_VERSION     := v4.3.3
KIND_VERSION     := v0.33.0
CONTROLLER_GEN_VERSION := v0.23.0
ENVTEST_VERSION  := v0.25.3
# The Kubernetes version the API tests run against: the oldest one supported.
ENVTEST_K8S      := 1.35
BIN              := $(CURDIR)/bin

.PHONY: test-stores e2e test-browser test-chart test-journeys test test-go test-console lint lint-go lint-console licences chart tools build generate

# make -j runs the parts side by side.
test: test-go test-console
lint: lint-go lint-console chart licences

# The API tests run against a real Kubernetes API server.
test-go: $(BIN)/setup-envtest
	KUBEBUILDER_ASSETS="$$($(BIN)/setup-envtest use $(ENVTEST_K8S) --bin-dir $(BIN)/envtest -p path)" go test -race ./...

# The end-to-end tests, on a throwaway cluster in Docker. ARGS="-run TestDatabases" picks some.
e2e: $(BIN)/kind
	hack/e2e.sh $(ARGS)

# Writes config/ and the generated Go code, from the types in api/ and the markers in internal/.
generate: $(BIN)/controller-gen console/node_modules
	$(BIN)/controller-gen object crd paths=./api/... output:crd:dir=config/crd
	$(BIN)/controller-gen rbac:roleName=isotope-controller webhook paths=./internal/controller/... paths=./internal/admission/... paths=./internal/engine/... output:rbac:dir=config/rbac output:webhook:dir=config/webhook
	$(BIN)/controller-gen rbac:roleName=isotope-api,fileName=api.yaml paths=./internal/api/... output:rbac:dir=config/rbac
	go run ./hack/apidescription docs/api/openapi.yaml
	cd console && npm run generate
	rm -rf charts/isotope/files && mkdir -p charts/isotope/files && cp -r config/crd config/rbac config/webhook charts/isotope/files/

test-console: console/node_modules
	cd console && npm test

# The release tests of object stores, each on a throwaway cluster, and the list made from them.
test-stores: $(BIN)/kind
	go run ./hack/stores $(ARGS)

# The built console in a real browser, against the API server.
test-browser: $(BIN)/setup-envtest console/node_modules
	cd console && npx vite build && npx playwright install chromium-headless-shell
	KUBEBUILDER_ASSETS="$$($(BIN)/setup-envtest use $(ENVTEST_K8S) --bin-dir $(BIN)/envtest -p path)" go test -tags browser -count=1 -run 'TestConsole|TestSetup|TestChanges' -v ./internal/api

lint-go: $(BIN)/golangci-lint
	go vet ./...
	$(BIN)/golangci-lint run

lint-console: console/node_modules
	cd console && npm run lint && npm run build

licences:
	go run ./hack/licencecheck -npm console/package-lock.json

# Installs the chart on throwaway clusters.
test-chart: $(BIN)/helm $(BIN)/kind
	hack/chart.sh

# Does what people and agents do, with the whole product on a throwaway cluster.
test-journeys: $(BIN)/helm $(BIN)/kind console/node_modules
	cd console && npx playwright install chromium-headless-shell
	hack/chart.sh journeys $(ARGS)

chart: $(BIN)/helm
	$(BIN)/helm lint --strict charts/isotope -f test/chart/values.yaml
	$(BIN)/helm template isotope charts/isotope --kube-version 1.35.0 -f test/chart/values.yaml >/dev/null
	$(BIN)/helm template isotope charts/isotope --kube-version 1.35.0 -f test/chart/values.yaml --set monitoring.enabled=true >/dev/null
	(echo "groups:"; sed "s/^/  /" charts/isotope/monitoring/alerts.yaml) | docker run --rm -i -v $(CURDIR)/test/alerts:/tests:ro --tmpfs /rules:mode=1777 --entrypoint sh $(PROMETHEUS_IMAGE) \
	  -c 'cat >/rules/alerts.yaml && promtool check rules --lint=all --lint-fatal /rules/alerts.yaml && promtool test rules /tests/alerts_test.yaml'

build:
	go build -o $(BIN)/ ./cmd/...

console/node_modules: console/package-lock.json
	cd console && npm ci
	touch $@

tools: $(BIN)/golangci-lint $(BIN)/helm $(BIN)/kind

$(BIN)/golangci-lint:
	GOBIN=$(BIN) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VERSION)
$(BIN)/helm:
	GOBIN=$(BIN) go install helm.sh/helm/v4/cmd/helm@$(HELM_VERSION)
$(BIN)/kind:
	GOBIN=$(BIN) go install sigs.k8s.io/kind@$(KIND_VERSION)
$(BIN)/controller-gen:
	GOBIN=$(BIN) go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_GEN_VERSION)
$(BIN)/setup-envtest:
	GOBIN=$(BIN) go install sigs.k8s.io/controller-runtime/tools/setup-envtest@$(ENVTEST_VERSION)
