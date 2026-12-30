# Pinned tools are built into bin/, which git ignores. CI uses the same targets.
GOLANGCI_VERSION := v2.16.0
HELM_VERSION     := v4.3.3
KIND_VERSION     := v0.33.0
BIN              := $(CURDIR)/bin

.PHONY: test test-go test-console lint lint-go lint-console licences chart tools build

# make -j runs the parts side by side.
test: test-go test-console
lint: lint-go lint-console chart licences

test-go:
	go test -race ./...

test-console: console/node_modules
	cd console && npm test

lint-go: $(BIN)/golangci-lint
	go vet ./...
	$(BIN)/golangci-lint run

lint-console: console/node_modules
	cd console && npm run lint && npm run build

licences:
	go run ./hack/licencecheck -npm console/package-lock.json

chart: $(BIN)/helm
	$(BIN)/helm lint --strict charts/isotope
	$(BIN)/helm template isotope charts/isotope --kube-version 1.35.0 >/dev/null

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
