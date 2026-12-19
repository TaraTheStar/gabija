# gabija — tends the hearth. Build orchestration.
# CGO stays off so the binary is static and looks users up without libc.

export CGO_ENABLED=0

VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -ldflags "-X main.version=$(VERSION)"

.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

.PHONY: build
build: ## Build gabija into ./bin
	go build -trimpath $(LDFLAGS) -o bin/gabija ./cmd/gabija

# The release workflow runs the same script, so the same commit built with
# the same Go gives the archive a tag publishes, byte for byte.
DISTNAME := gabija_$(VERSION)_linux_amd64

.PHONY: dist
dist: ## Build a release tree + tarball for linux/amd64
	./scripts/package.sh $(VERSION)
	@cd dist && sha256sum $(DISTNAME).tar.gz > checksums.txt

.PHONY: verify
verify: ## Rebuild a published archive and compare: make verify ARCHIVE=...
	./scripts/verify.sh $(ARCHIVE)

.PHONY: render
render: build ## Print the llama-swap config the built-in channel produces
	./bin/gabija --local /nonexistent render

.PHONY: lint
lint: ## Run golangci-lint, showing every finding
	golangci-lint run --max-issues-per-linter 0 --max-same-issues 0 ./...

.PHONY: test
test: ## Run all tests
	go test ./...

.PHONY: test-root
test-root: ## Run the tests that need root, inside a rootless user namespace
	go test -c -o bin/sys.test ./internal/sys
	podman unshare ./bin/sys.test -test.v

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: fmt
fmt: ## Format all Go files
	gofmt -w .

.PHONY: fmt-check
fmt-check: ## Fail if any file is not gofmt-clean
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

.PHONY: tidy
tidy: ## go mod tidy
	go mod tidy

.PHONY: clean
clean: ## Remove build artifacts
	rm -rf bin dist

.PHONY: check
check: fmt-check vet test build ## The pre-commit gate: fmt-check + vet + test + build
