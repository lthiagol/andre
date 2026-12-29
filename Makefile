# andre: `make help` lists the targets. They follow the house pattern
# (coding/conventions, makefile-pattern-definition.md); CI checks that.

BIN     := bin/andre
# Only v2 tags and later count: the older ones are the Rust version.
VERSION ?= $(shell git describe --tags --match 'v[2-9]*' --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION)
# The folders with Go code, so gofmt never walks .cache/.
GO_DIRS := $(wildcard cmd internal e2e)

# This repo's own build cache, so `make clean` never touches the one every
# other project shares. Downloaded modules stay in Go's shared module cache.
GOCACHE := $(CURDIR)/.cache/go-build
export GOCACHE

# Where install and uninstall work. DESTDIR stages the tree elsewhere.
BINDIR ?= $(HOME)/bin

# Arguments for `make run`, e.g. make run ARGS="--version"
ARGS ?=

# The mocked world for demo and demo-shell: e2e/world.
SCENARIO ?= synced
MACHINE  ?= workbench
WORLD    := go run ./e2e/world/cmd/world -dir .demo -scenario "$(SCENARIO)" -machine "$(MACHINE)"

.DEFAULT_GOAL := help

.PHONY: build ci clean demo demo-shell doctor fmt fmt-check gate help install lint run screenshots test test-all test-e2e uninstall

build: ## build bin/andre with the version from git
	go build -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/andre

# No build here: it must pass on a fresh clone and leave no artifacts.
ci: fmt-check lint test ## what CI runs: fmt-check + lint + test (no build)

clean: ## remove bin/, .demo/ and this repo's own Go cache
	rm -rf bin .cache .demo

demo: build ## run andre in a fresh mocked world (SCENARIO=conflict MACHINE=server)
	@$(WORLD) andre $(ARGS)

demo-shell: build ## open a shell in a fresh mocked world, with andre on PATH
	@$(WORLD)

doctor: ## check what andre needs on this machine; changes nothing
	./scripts/doctor.sh

fmt: ## format the Go code
	gofmt -w $(GO_DIRS)

fmt-check: ## fail if any Go file needs formatting
	@out="$$(gofmt -l $(GO_DIRS))" || exit 1; if [ -n "$$out" ]; then echo "run make fmt:"; echo "$$out"; exit 1; fi

gate: ci test-all build ## before a tag: ci + test-all + build

help: ## list the targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  %-11s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

install: build ## build, then install into ~/bin (BINDIR=/dir for another place)
	mkdir -p -- "$(DESTDIR)$(BINDIR)"
	install -m 0755 $(BIN) "$(DESTDIR)$(BINDIR)/andre"

lint: ## run go vet
	go vet ./...
	go vet -tags e2e ./e2e/...

run: ## run andre without installing it (ARGS="...")
	@go run -ldflags '$(LDFLAGS)' ./cmd/andre $(ARGS)

screenshots: ## take the pictures of docs/screenshots again (needs vhs)
	./scripts/screenshots.sh

# HOME and the XDG folders are a fresh temp folder, removed at the end, so no
# test can reach the real home. Go's own folders are pinned first.
SANDBOX = h="$$(mktemp -d)" && h="$$(cd "$$h" && pwd -P)" && trap 'rm -rf "$$h"' EXIT && \
	GOMODCACHE="$$(go env GOMODCACHE)" GOPATH="$$(go env GOPATH)" GOENV="$$(go env GOENV)" \
	TMPDIR="$$(cd "$${TMPDIR:-/tmp}" && pwd -P)" HOME="$$h" XDG_CONFIG_HOME="$$h/.config" XDG_DATA_HOME="$$h/.local/share" \
	XDG_STATE_HOME="$$h/.local/state" XDG_CACHE_HOME="$$h/.cache" \
	go test

test: ## run the fast tests in a temp home
	@$(SANDBOX) ./...

test-all: test test-e2e ## test + every test-* tier

test-e2e: ## run the real andre in the mocked world (needs stow)
	@$(SANDBOX) -count=1 -tags e2e ./e2e

uninstall: ## remove the installed andre
	rm -f -- "$(DESTDIR)$(BINDIR)/andre"
