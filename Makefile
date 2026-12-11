GO ?= go
VERSION ?= $(or $(shell git describe --tags --always --dirty 2>/dev/null),dev)
# Without -trimpath the build cache keys include the checkout path, so every worktree fills the cache with its own copy.
export GOFLAGS := -trimpath $(GOFLAGS)
# The only GoReleaser pin: the release workflow runs make dist too.
GORELEASER ?= $(GO) run github.com/goreleaser/goreleaser/v2@v2.18.3
# The release workflow clears this to build the tagged version.
DIST_FLAGS ?= --snapshot
# golangci-lint is pinned in its own module so its dependencies stay out of the main module.
GOLANGCI_LINT ?= $(GO) tool -modfile=tools/go.mod golangci-lint
# Each native contract owns API containers; budget tests independently of CPU count.
CONTRACT_PARALLEL ?= 2

.PHONY: build dist bundle test test-race test-contract test-contract-queued schemas docs notices check-notices check-vuln lint review-duplication check-repo check check-fast hooks

build:
	mkdir -p bin
	$(GO) build -buildvcs=false -trimpath -ldflags="-X main.version=$(VERSION)" -o bin/grmps ./cmd/grmps

dist:
	$(GORELEASER) release $(DIST_FLAGS) --clean
	$(MAKE) bundle

# Packs the desktop bundles from the release binaries and adds them to dist/checksums.txt.
bundle:
	python3 scripts/desktop-bundles.py dist

test:
	$(GO) test -shuffle=on ./...

test-race:
	$(GO) test -race -shuffle=on ./...

# Contract tests run against the pinned Gramps Web API image; the timeout allows for its first pull.
test-contract:
	GRMPS_CONTRACT=1 $(GO) test -count=1 -timeout=30m -parallel=$(CONTRACT_PARALLEL) -v ./internal/contract

test-contract-queued:
	GRMPS_CONTRACT=1 GRMPS_CONTRACT_QUEUED=1 $(GO) test -count=1 -timeout=30m -parallel=$(CONTRACT_PARALLEL) -v ./internal/contract -run '^TestQueued'

# Rewrites the embedded OpenAPI document, query model and field titles from the pinned image.
schemas:
	GRMPS_CONTRACT=1 GRMPS_CONTRACT_REGENERATE=1 $(GO) test -count=1 -timeout=30m ./internal/contract -run '^TestPinnedNative.*Regeneration$$'

docs:
	$(GO) run ./cmd/gendocs -output docs/cli.md

notices:
	$(GO) run ./cmd/gennotices -output THIRD_PARTY_NOTICES

# Lists packages for every release platform, which can download a dependency linked on another platform only.
check-notices:
	$(GO) run ./cmd/gennotices -check -output THIRD_PARTY_NOTICES

check-vuln:
	$(GO) tool govulncheck ./cmd/grmps

lint:
	$(GOLANGCI_LINT) fmt --diff
	$(GOLANGCI_LINT) run ./...

# Findings are advisory. Configuration and execution errors still fail the target.
review-duplication:
	$(GOLANGCI_LINT) run --config .golangci-dupl.yml --issues-exit-code 0 ./...

check-repo: lint
	$(GO) mod tidy -diff
	cd tools && $(GO) mod tidy -diff
	$(MAKE) check-notices

check: check-repo
	$(MAKE) test-race
	$(MAKE) check-vuln

# The pre-commit subset: offline and without the race detector; make check remains the gate before pushing.
check-fast: lint
	$(GO) test -short ./...

hooks:
	git config core.hooksPath .githooks
