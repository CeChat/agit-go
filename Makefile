.DEFAULT_GOAL := help

BINARY   ?= aggo
PKG      ?= ./cmd/aggo
VERSION  ?= $(shell v=$$(git describe --tags --abbrev=0 2>/dev/null | sed -E 's/^(aggo-)?v//'); echo "$${v:-0.4.0}")
GO       ?= go
FUZZTIME ?= 5s
DIST_DIR ?= dist
LDFLAGS  := -s -w -X github.com/CeChat/agit-go/internal/commands.Version=$(VERSION)

CROSS_TARGETS := \
	x86_64-unknown-linux-musl:linux:amd64: \
	aarch64-unknown-linux-musl:linux:arm64: \
	x86_64-apple-darwin:darwin:amd64: \
	aarch64-apple-darwin:darwin:arm64: \
	x86_64-pc-windows-msvc:windows:amd64:.exe

.PHONY: help build install test test-race cover fuzz vet cross-build clean

help: ## Show available make targets
	@awk 'BEGIN {FS = ":.*## "; printf "Usage: make <target> [VERSION=%s]\n\nTargets:\n", "$(VERSION)"} \
		/^[a-zA-Z0-9_-]+:.*## / {printf "  %-14s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build static local binary with version ldflags
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) $(PKG)

install: ## Install aggo into GOBIN / GOPATH/bin
	CGO_ENABLED=0 $(GO) install -trimpath -ldflags "$(LDFLAGS)" $(PKG)

test: ## Run unit and integration test suite
	$(GO) test -count=1 ./...

test-race: vet ## Run go vet and test suite with Go race detector
	$(GO) test -race -count=1 ./...

cover: ## Generate coverage.out and print total coverage percentage
	$(GO) test -coverprofile=coverage.out ./...
	@$(GO) tool cover -func=coverage.out | tail -n 1

fuzz: ## Run short fuzz checks (FUZZTIME=5s) across discovered Fuzz targets
	@set -eu; \
	found=0; \
	for pkg in $$($(GO) list ./...); do \
		dir=$$($(GO) list -f '{{.Dir}}' "$$pkg"); \
		targets=$$(grep -hE '^func Fuzz[A-Za-z0-9_]+\(' "$$dir"/*_test.go 2>/dev/null | sed -E 's/^func (Fuzz[A-Za-z0-9_]+)\(.*/\1/' || true); \
		for fn in $$targets; do \
			found=1; \
			echo "==> fuzz $$pkg :: $$fn ($(FUZZTIME))"; \
			$(GO) test -run=^$$ -fuzz="^$$fn$$" -fuzztime=$(FUZZTIME) "$$pkg"; \
		done; \
	done; \
	if [ "$$found" -eq 0 ]; then \
		echo "No Fuzz* targets found; running go test -short ./..."; \
		$(GO) test -short ./...; \
	fi

vet: ## Run go vet across all packages
	$(GO) vet ./...

cross-build: ## Build all 5 static CGO_ENABLED=0 release targets into dist/
	@set -eu; \
	for spec in $(CROSS_TARGETS); do \
		target=$${spec%%:*}; rest=$${spec#*:}; \
		goos=$${rest%%:*}; rest=$${rest#*:}; \
		goarch=$${rest%%:*}; ext=$${rest#*:}; \
		out="$(DIST_DIR)/$$target/$(BINARY)$$ext"; \
		mkdir -p "$(DIST_DIR)/$$target"; \
		echo "==> building $$out ($$goos/$$goarch)"; \
		CGO_ENABLED=0 GOOS="$$goos" GOARCH="$$goarch" \
			$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o "$$out" $(PKG); \
	done

clean: ## Remove build outputs, dist/, and coverage artifacts
	rm -rf $(BINARY) $(BINARY).exe $(DIST_DIR) coverage.out
