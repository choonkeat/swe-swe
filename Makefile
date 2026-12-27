.PHONY: build test test-build-tmp _golden-update browser-backend-image test-browser-backend-image test-js test-www test-cli test-mcp-lazy-init test-mcp-cli-proxy check-mcp-cli-proxy-sync sync-mcp-cli-proxy test-mcp check-mcp-sync sync-mcp test-server test-git-sign-swe-swe test-swe-npx test-prctx check-prctx-sync sync-prctx test-swe-run check-swe-run-sync sync-swe-run test-e2e test-e2e-single-port test-e2e-portal test-e2e-llm test-full-e2e clean swe-swe-init swe-swe-test swe-swe-run swe-swe-stop swe-swe-clean golden-update deploy/digitalocean check-gomod-sync build-platforms publish publish-dry bump docs ascii-check ascii-fix e2e-up-simple e2e-up-compose e2e-up-single-port e2e-test e2e-down tunnel-up-manual tunnel-down-manual

build: build-cli

# Each build of cmd/swe-swe caches a ~60MB archive per platform (it embeds the
# dockerless payload) and Go keeps entries for 5 days, so the cache reached
# 57GB. Drop big entries unused for 2 hours; Go rebuilds them on demand. Go
# refreshes a used entry's mtime at most once an hour, so a 2 hour limit leaves
# builds running in other sessions alone.
PRUNE_GO_CACHE = find "$$(go env GOCACHE)" -type f -size +20M -mmin +120 -delete || true

# Scratch folder for the targets below that copy sources out of the tree. It is
# named after this checkout: with one fixed folder, builds running in two
# worktrees at once mixed their sources, which could put one branch's code into
# the other's release binaries.
BUILD_TMP := /tmp/swe-swe-build-$(shell printf %s '$(CURDIR)' | cksum | cut -d' ' -f1)

CONTAINER_TEMPLATES := cmd/swe-swe/templates/container

test: ascii-check check-gomod-sync check-prctx-sync check-mcp-cli-proxy-sync check-mcp-sync check-swe-run-sync test-cli test-js test-www test-mcp-lazy-init test-mcp-cli-proxy test-mcp test-server test-git-sign-swe-swe test-swe-npx test-prctx test-swe-run test-browser-backend-image test-build-tmp
	@$(PRUNE_GO_CACHE)

# ASCII-only lint: fail if source files contain non-ASCII characters not in per-file allowlist
# See scripts/ascii-allowlist.txt for the per-file character allowlist
ascii-check:
	@bash scripts/ascii-check.sh

# Auto-replace accidental non-ASCII characters (uses bash for $'...' hex escapes)
ascii-fix:
	@bash scripts/ascii-fix.sh

test-cli: dockerless-payload
	go test -v ./cmd/swe-swe

# Browser-side unit tests for the pure modules in the server template's
# static/modules/. They existed but nothing ran them, so a regression in
# (say) the credential auto-restore logic reached users unchallenged.
test-js:
	cd $(SERVER_TEMPLATE)/static/modules && node --test

# The setup page (www/index.html) drives every answer through real DOM, so it
# needs a browser. Skips itself -- it does not fail -- when Playwright or a
# launchable chromium is missing, so this stays safe in the default chain.
test-www:
	node --test www/setup-page.test.mjs

test-mcp-lazy-init:
	go test -v ./cmd/mcp-lazy-init

# mcp-cli-proxy canonical source lives in cmd/mcp-cli-proxy (with tests); a
# non-test copy is bundled into the container image via
# cmd/swe-swe/templates/host/mcp-cli-proxy.
test-mcp-cli-proxy:
	go test -v ./cmd/mcp-cli-proxy

# Guard against the bundled mcp-cli-proxy copy drifting from the tested one.
check-mcp-cli-proxy-sync:
	@for f in cmd/mcp-cli-proxy/*.go; do \
		case "$$f" in *_test.go) continue;; esac; \
		t="cmd/swe-swe/templates/host/mcp-cli-proxy/$$(basename $$f)"; \
		if ! diff -q "$$f" "$$t" >/dev/null 2>&1; then \
			echo "mcp-cli-proxy bundle out of sync: $$f != $$t"; \
			echo "run: make sync-mcp-cli-proxy"; \
			diff "$$f" "$$t" || true; \
			exit 1; \
		fi; \
	done
	@echo "mcp-cli-proxy bundle in sync."

# Regenerate the bundled mcp-cli-proxy copy from the canonical source.
sync-mcp-cli-proxy:
	@rm -f cmd/swe-swe/templates/host/mcp-cli-proxy/*.go
	@for f in cmd/mcp-cli-proxy/*.go; do \
		case "$$f" in *_test.go) continue;; esac; \
		cp "$$f" cmd/swe-swe/templates/host/mcp-cli-proxy/; \
	done
	@echo "mcp-cli-proxy bundle synced from cmd/mcp-cli-proxy."

# mcp canonical source lives in cmd/mcp (with tests); a non-test copy is bundled
# into the container image via cmd/swe-swe/templates/host/mcp.
test-mcp:
	go test -v ./cmd/mcp

# Guard against the bundled mcp copy drifting from the tested one.
check-mcp-sync:
	@for f in cmd/mcp/*.go; do \
		case "$$f" in *_test.go) continue;; esac; \
		t="cmd/swe-swe/templates/host/mcp/$$(basename $$f)"; \
		if ! diff -q "$$f" "$$t" >/dev/null 2>&1; then \
			echo "mcp bundle out of sync: $$f != $$t"; \
			echo "run: make sync-mcp"; \
			diff "$$f" "$$t" || true; \
			exit 1; \
		fi; \
	done
	@echo "mcp bundle in sync."

# Regenerate the bundled mcp copy from the canonical source.
sync-mcp:
	@rm -f cmd/swe-swe/templates/host/mcp/*.go
	@for f in cmd/mcp/*.go; do \
		case "$$f" in *_test.go) continue;; esac; \
		cp "$$f" cmd/swe-swe/templates/host/mcp/; \
	done
	@echo "mcp bundle synced from cmd/mcp."

# prctx canonical source lives in cmd/prctx (with tests); a non-test copy is
# bundled into the container image via cmd/swe-swe/templates/host/prctx.
test-prctx:
	go test -v ./cmd/prctx

# Guard against the bundled prctx copy drifting from the tested canonical one.
# Compares every non-test .go file; fails with a diff if they differ.
check-prctx-sync:
	@for f in cmd/prctx/*.go; do \
		case "$$f" in *_test.go) continue;; esac; \
		t="cmd/swe-swe/templates/host/prctx/$$(basename $$f)"; \
		if ! diff -q "$$f" "$$t" >/dev/null 2>&1; then \
			echo "prctx bundle out of sync: $$f != $$t"; \
			echo "run: make sync-prctx"; \
			diff "$$f" "$$t" || true; \
			exit 1; \
		fi; \
	done
	@echo "prctx bundle in sync."

# Regenerate the bundled prctx copy from the canonical cmd/prctx source.
sync-prctx:
	@rm -f cmd/swe-swe/templates/host/prctx/*.go
	@for f in cmd/prctx/*.go; do \
		case "$$f" in *_test.go) continue;; esac; \
		cp "$$f" cmd/swe-swe/templates/host/prctx/; \
	done
	@echo "prctx bundle synced from cmd/prctx."

# swe-run canonical source lives in cmd/swe-run (with tests); a non-test copy is
# bundled into the container image via cmd/swe-swe/templates/host/swe-run. It is
# the foreman-compatible Procfile runner installed on every session's PATH.
test-swe-run:
	go test -v ./cmd/swe-run

# Guard against the bundled swe-run copy drifting from the tested canonical one.
check-swe-run-sync:
	@for f in cmd/swe-run/*.go; do \
		case "$$f" in *_test.go) continue;; esac; \
		t="cmd/swe-swe/templates/host/swe-run/$$(basename $$f)"; \
		if ! diff -q "$$f" "$$t" >/dev/null 2>&1; then \
			echo "swe-run bundle out of sync: $$f != $$t"; \
			echo "run: make sync-swe-run"; \
			diff "$$f" "$$t" || true; \
			exit 1; \
		fi; \
	done
	@echo "swe-run bundle in sync."

# Regenerate the bundled swe-run copy from the canonical cmd/swe-run source.
sync-swe-run:
	@rm -f cmd/swe-swe/templates/host/swe-run/*.go
	@for f in cmd/swe-run/*.go; do \
		case "$$f" in *_test.go) continue;; esac; \
		cp "$$f" cmd/swe-swe/templates/host/swe-run/; \
	done
	@echo "swe-run bundle synced from cmd/swe-run."

# Test the swe-swe-server template code
# Copies template to temp dir, sets up go.mod, runs tests, syncs go.sum back
SERVER_TEMPLATE := cmd/swe-swe/templates/host/swe-swe-server
TEST_SERVER_ARGS ?=
test-server:
	@rm -rf $(BUILD_TMP)/swe-swe-server-test
	@mkdir -p $(BUILD_TMP)/swe-swe-server-test
	@cp -r $(SERVER_TEMPLATE)/* $(BUILD_TMP)/swe-swe-server-test/
	@mkdir -p $(BUILD_TMP)/swe-swe-server-test/testdata
	@cp cmd/swe-swe/templates/host/swe-swe-env.sh $(BUILD_TMP)/swe-swe-server-test/testdata/
	@mkdir -p $(BUILD_TMP)/swe-swe-server-test/container-templates/.swe-swe/docs
	@cp $(CONTAINER_TEMPLATES)/.swe-swe/docs/* $(BUILD_TMP)/swe-swe-server-test/container-templates/.swe-swe/docs/
	@mv $(BUILD_TMP)/swe-swe-server-test/go.mod.txt $(BUILD_TMP)/swe-swe-server-test/go.mod
	@mv $(BUILD_TMP)/swe-swe-server-test/go.sum.txt $(BUILD_TMP)/swe-swe-server-test/go.sum
	cd $(BUILD_TMP)/swe-swe-server-test && go mod tidy && go test -v $(TEST_SERVER_ARGS) ./...
	@cp $(BUILD_TMP)/swe-swe-server-test/go.sum $(SERVER_TEMPLATE)/go.sum.txt
	@rm -rf $(BUILD_TMP)/swe-swe-server-test

# Build the standalone swe-swe-fork-convo CLI for local iteration.
# The source lives inside the swe-swe-server template (so the server can
# import the same forkconvo package), so we mirror the test-server flow:
# copy out, rename go.mod.txt -> go.mod, then `go build`.
.PHONY: swe-swe-fork-convo
swe-swe-fork-convo:
	@rm -rf $(BUILD_TMP)/swe-swe-fork-convo-build
	@mkdir -p $(BUILD_TMP)/swe-swe-fork-convo-build
	@cp -r $(SERVER_TEMPLATE)/. $(BUILD_TMP)/swe-swe-fork-convo-build/
	@mv $(BUILD_TMP)/swe-swe-fork-convo-build/go.mod.txt $(BUILD_TMP)/swe-swe-fork-convo-build/go.mod
	@mv $(BUILD_TMP)/swe-swe-fork-convo-build/go.sum.txt $(BUILD_TMP)/swe-swe-fork-convo-build/go.sum
	@mkdir -p bin
	cd $(BUILD_TMP)/swe-swe-fork-convo-build && go build -o $(CURDIR)/bin/swe-swe-fork-convo ./cmd/swe-swe-fork-convo
	@rm -rf $(BUILD_TMP)/swe-swe-fork-convo-build
	@echo "built: bin/swe-swe-fork-convo"

# --- Dockerless embedded payload ---
# Build the static-linux helper binaries the `swe-swe` CLI go:embeds and
# dumps on `swe-swe init --dockerless` (and that the thin Dockerfile COPYs).
# All are CGO_ENABLED=0 so one Linux set runs on alpine/bookworm/slim alike.
# The payload carries host binaries for the CLI's own OS/arch (dockerless
# dumps them on the host; Docker mode builds in-container). Build for the host
# GOOS/GOARCH: linux-* on Linux, darwin-* on macOS (Phase 6). The outputs are
# build artifacts (gitignored); a committed .gitkeep keeps the go:embed
# directive compilable without them.
DOCKERLESS_PAYLOAD_DIR := cmd/swe-swe/dockerless-payload
DOCKERLESS_OS := $(shell go env GOOS)
DOCKERLESS_ARCH := $(shell go env GOARCH)
DOCKERLESS_BIN := $(DOCKERLESS_PAYLOAD_DIR)/bin/$(DOCKERLESS_OS)-$(DOCKERLESS_ARCH)
# Pinned swe-swe-tunnel client ref embedded in the dockerless payload so
# tunnel mode works with no Docker. KEEP IN SYNC with the Dockerfile's
# SWE_SWE_TUNNEL_REF ARG (templates/host/Dockerfile).
SWE_SWE_TUNNEL_REF := 0d5d65a879d4b68379f24b41e1ce8aa3a812010e
.PHONY: dockerless-payload _payload-helper _payload-helper-multi
dockerless-payload:
	@rm -rf $(DOCKERLESS_BIN)
	@mkdir -p $(DOCKERLESS_BIN)
	@# server + fork-convo share the swe-swe-server module; mirror the
	@# test-server copy-out flow (go.mod.txt -> go.mod) so the build sees the
	@# same module shape the container build produces.
	@rm -rf $(BUILD_TMP)/swe-swe-payload-server
	@mkdir -p $(BUILD_TMP)/swe-swe-payload-server
	@cp -r $(SERVER_TEMPLATE)/. $(BUILD_TMP)/swe-swe-payload-server/
	@mkdir -p $(BUILD_TMP)/swe-swe-payload-server/container-templates/.swe-swe/docs
	@cp $(CONTAINER_TEMPLATES)/.swe-swe/docs/* $(BUILD_TMP)/swe-swe-payload-server/container-templates/.swe-swe/docs/
	@mv $(BUILD_TMP)/swe-swe-payload-server/go.mod.txt $(BUILD_TMP)/swe-swe-payload-server/go.mod
	@mv $(BUILD_TMP)/swe-swe-payload-server/go.sum.txt $(BUILD_TMP)/swe-swe-payload-server/go.sum
	cd $(BUILD_TMP)/swe-swe-payload-server && go mod tidy && \
		CGO_ENABLED=0 GOOS=$(DOCKERLESS_OS) GOARCH=$(DOCKERLESS_ARCH) go build -ldflags="-s -w" -o $(CURDIR)/$(DOCKERLESS_BIN)/swe-swe-server . && \
		CGO_ENABLED=0 GOOS=$(DOCKERLESS_OS) GOARCH=$(DOCKERLESS_ARCH) go build -ldflags="-s -w" -o $(CURDIR)/$(DOCKERLESS_BIN)/swe-swe-fork-convo ./cmd/swe-swe-fork-convo
	@cp $(BUILD_TMP)/swe-swe-payload-server/go.sum $(SERVER_TEMPLATE)/go.sum.txt
	@rm -rf $(BUILD_TMP)/swe-swe-payload-server
	@# stdlib-only helpers: each is a standalone `go mod init` build, exactly
	@# as the Dockerfile builds them.
	@$(MAKE) _payload-helper NAME=mcp-lazy-init
	@$(MAKE) _payload-helper NAME=swe-swe-broker-probe
	@$(MAKE) _payload-helper NAME=git-credential-swe-swe
	@$(MAKE) _payload-helper NAME=git-sign-swe-swe
	@$(MAKE) _payload-helper NAME=swe-npx
	@# MCP-less mode: per-server stdio adapter + the agent-facing `mcp` client.
	@$(MAKE) _payload-helper NAME=mcp-cli-proxy
	@$(MAKE) _payload-helper NAME=mcp
	@# swe-run is a multi-file stdlib-only package (Procfile runner); build the
	@# whole dir, mirroring how the Dockerfile builds it.
	@$(MAKE) _payload-helper-multi NAME=swe-run
	@# swe-swe-tunnel client (external repo, pinned ref) -- enables tunnel mode
	@# in dockerless. Built in a throwaway module via `go build -o` rather than
	@# `go install` so it cross-compiles (go install refuses cross-builds when
	@# GOBIN is set); resolves via GOPROXY, matching the Dockerfile.
	@rm -rf $(BUILD_TMP)/swe-swe-payload-tunnel
	@mkdir -p $(BUILD_TMP)/swe-swe-payload-tunnel
	cd $(BUILD_TMP)/swe-swe-payload-tunnel && go mod init tunnelbuild >/dev/null 2>&1 && \
		go get github.com/choonkeat/swe-swe-tunnel/cmd/swe-swe-tunnel@$(SWE_SWE_TUNNEL_REF) >/dev/null 2>&1 && \
		CGO_ENABLED=0 GOOS=$(DOCKERLESS_OS) GOARCH=$(DOCKERLESS_ARCH) go build -ldflags="-s -w" \
		-o $(CURDIR)/$(DOCKERLESS_BIN)/swe-swe-tunnel \
		github.com/choonkeat/swe-swe-tunnel/cmd/swe-swe-tunnel
	@rm -rf $(BUILD_TMP)/swe-swe-payload-tunnel
	@echo "dockerless payload built: $(DOCKERLESS_BIN)"

# Thin swe-swe/browser-backend image: the relocatable Agent View allocation
# service. Reuses the static swe-swe-server from the dockerless payload (run as
# `-mode browser-backend`) + only the display stack. See docker/browser-backend.
# The image is a Linux container regardless of build host, so force a linux
# payload (the server is CGO-free and cross-compiles to linux from macOS too).
browser-backend-image:
	$(MAKE) dockerless-payload DOCKERLESS_OS=linux
	scripts/build-browser-backend-image.sh $(DOCKERLESS_ARCH)

# The image must be built from a small context, never the whole checkout.
test-browser-backend-image:
	bash scripts/build-browser-backend-image_test.sh

# Builds in two checkouts must not share a scratch folder.
test-build-tmp:
	bash scripts/build-tmp_test.sh

_payload-helper:
	@rm -rf $(BUILD_TMP)/swe-swe-payload-$(NAME)
	@mkdir -p $(BUILD_TMP)/swe-swe-payload-$(NAME)
	@cp cmd/swe-swe/templates/host/$(NAME)/main.go $(BUILD_TMP)/swe-swe-payload-$(NAME)/main.go
	@cp cmd/swe-swe/templates/host/$(NAME)/go.mod.txt $(BUILD_TMP)/swe-swe-payload-$(NAME)/go.mod
	cd $(BUILD_TMP)/swe-swe-payload-$(NAME) && \
		CGO_ENABLED=0 GOOS=$(DOCKERLESS_OS) GOARCH=$(DOCKERLESS_ARCH) go build -ldflags="-s -w" -o $(CURDIR)/$(DOCKERLESS_BIN)/$(NAME) .
	@rm -rf $(BUILD_TMP)/swe-swe-payload-$(NAME)

# Like _payload-helper but for multi-file stdlib-only packages: copies every
# *.go plus go.mod.txt from the bundled template dir.
_payload-helper-multi:
	@rm -rf $(BUILD_TMP)/swe-swe-payload-$(NAME)
	@mkdir -p $(BUILD_TMP)/swe-swe-payload-$(NAME)
	@cp cmd/swe-swe/templates/host/$(NAME)/*.go $(BUILD_TMP)/swe-swe-payload-$(NAME)/
	@cp cmd/swe-swe/templates/host/$(NAME)/go.mod.txt $(BUILD_TMP)/swe-swe-payload-$(NAME)/go.mod
	cd $(BUILD_TMP)/swe-swe-payload-$(NAME) && \
		CGO_ENABLED=0 GOOS=$(DOCKERLESS_OS) GOARCH=$(DOCKERLESS_ARCH) go build -ldflags="-s -w" -o $(CURDIR)/$(DOCKERLESS_BIN)/$(NAME) .
	@rm -rf $(BUILD_TMP)/swe-swe-payload-$(NAME)

# Test the git-sign-swe-swe wrapper template (stdlib only).
# The wrapper ships as a standalone binary built inside Dockerfile;
# we copy the sources plus the bundled go.mod.txt into a tmp module so the
# test runs against the same module shape that the container build produces.
GIT_SIGN_TEMPLATE := cmd/swe-swe/templates/host/git-sign-swe-swe
test-git-sign-swe-swe:
	@rm -rf $(BUILD_TMP)/git-sign-swe-swe-test
	@mkdir -p $(BUILD_TMP)/git-sign-swe-swe-test
	@cp $(GIT_SIGN_TEMPLATE)/*.go $(BUILD_TMP)/git-sign-swe-swe-test/
	@cp $(GIT_SIGN_TEMPLATE)/go.mod.txt $(BUILD_TMP)/git-sign-swe-swe-test/go.mod
	@cd $(BUILD_TMP)/git-sign-swe-swe-test && go test -v ./...
	@rm -rf $(BUILD_TMP)/git-sign-swe-swe-test

# Test the swe-npx helper template (stdlib only). Like git-sign-swe-swe, the
# helper ships as a standalone binary built inside Dockerfile / the dockerless
# payload; copy sources plus go.mod.txt into a tmp module so the test runs
# against the same module shape the real builds produce.
SWE_NPX_TEMPLATE := cmd/swe-swe/templates/host/swe-npx
test-swe-npx:
	@rm -rf $(BUILD_TMP)/swe-npx-test
	@mkdir -p $(BUILD_TMP)/swe-npx-test
	@cp $(SWE_NPX_TEMPLATE)/*.go $(BUILD_TMP)/swe-npx-test/
	@cp $(SWE_NPX_TEMPLATE)/go.mod.txt $(BUILD_TMP)/swe-npx-test/go.mod
	@cd $(BUILD_TMP)/swe-npx-test && go test -v ./...
	@rm -rf $(BUILD_TMP)/swe-npx-test

# Check that common dependencies between go.mod and template go.mod.txt have matching versions
TEMPLATE_GOMOD := cmd/swe-swe/templates/host/swe-swe-server/go.mod.txt
check-gomod-sync:
	@mkdir -p $(BUILD_TMP)
	@# Extract "module version" pairs, stripping comments and whitespace
	@grep -E '^\s*[a-z][a-z0-9.-]*\.[a-z]+/[^ ]+\s+v' go.mod | \
		sed 's|//.*||; s/^[[:space:]]*//' | awk '{print $$1, $$2}' | sort > $(BUILD_TMP)/gomod-main.txt
	@grep -E '^\s*[a-z][a-z0-9.-]*\.[a-z]+/[^ ]+\s+v' $(TEMPLATE_GOMOD) | \
		sed 's|//.*||; s/^[[:space:]]*//' | awk '{print $$1, $$2}' | sort > $(BUILD_TMP)/gomod-template.txt
	@# Find mismatches in common modules (go.mod is source of truth)
	@failed=0; \
	while IFS=' ' read -r mod ver; do \
		template_ver=$$(awk -v m="$$mod" '$$1 == m {print $$2}' $(BUILD_TMP)/gomod-template.txt); \
		if [ -n "$$template_ver" ] && [ "$$ver" != "$$template_ver" ]; then \
			if [ $$failed -eq 0 ]; then \
				echo "ERROR: go.mod.txt has version mismatches with go.mod:"; \
				failed=1; \
			fi; \
			echo "  $$mod"; \
			echo "    go.mod:     $$ver"; \
			echo "    go.mod.txt: $$template_ver"; \
		fi; \
	done < $(BUILD_TMP)/gomod-main.txt; \
	rm -f $(BUILD_TMP)/gomod-main.txt $(BUILD_TMP)/gomod-template.txt; \
	if [ $$failed -ne 0 ]; then exit 1; fi
	@echo "go.mod.txt in sync with go.mod"

# Legacy e2e (dockerfile-only mode, monolithic script)
test-e2e-legacy:
	./scripts/e2e.sh $(E2E_ARGS)

# --- Composable e2e targets ---
# Usage: make e2e-up-simple   -> bring up simple (dockerfile-only) mode
#        make e2e-up-compose  -> bring up compose (Traefik) mode
#        make e2e-test        -> run playwright tests against all running modes
#        make e2e-down        -> tear down all running modes
#        make test-e2e        -> full sequential flow: up, test, down for each mode
#        make test-e2e-dockerless       -> host-native (no Docker) full flow
#        make test-e2e-dockerless-smoke -> dockerless contract only (no browser)

e2e-up-simple:
	./scripts/e2e-up.sh simple

e2e-up-compose:
	./scripts/e2e-up.sh compose

e2e-up-single-port:
	./scripts/e2e-up.sh single-port

e2e-test:
	./scripts/e2e-test.sh $(E2E_ARGS)

e2e-down:
	./scripts/e2e-down.sh

# Host-native (dockerless) e2e: no Docker daemon. Boots the dumped server
# directly and asserts the dockerless contract (payload + serving endpoints).
e2e-dockerless:
	./scripts/e2e-dockerless.sh

test-e2e:
	./scripts/e2e-up.sh simple
	./scripts/e2e-test.sh simple $(E2E_ARGS) || (./scripts/e2e-down.sh simple; exit 1)
	./scripts/e2e-down.sh simple
	./scripts/e2e-up.sh compose
	./scripts/e2e-test.sh compose $(E2E_ARGS) || (./scripts/e2e-down.sh compose; exit 1)
	./scripts/e2e-down.sh compose

# Opt-in LLM capstone: the ONE journey that needs a live model provider --
# agent-browser drives Playwright MCP end-to-end (agent -> CDP -> screenshot).
# Excluded from `test-e2e` (slow + provider-flaky); run on demand / nightly.
# E2E_LLM=1 makes playwright.config.js run ONLY agent-browser.spec.js.
# Wildcard host-demux: brings the stack up with SWE_PUBLIC_HOSTNAME=lvh.me
# (every name under lvh.me is a real public record for 127.0.0.1) and sends
# real requests to {port}.lvh.me. Its own target because the apex changes what
# the WHOLE stack advertises -- tunnel.spec.js asserts the no-apex shape and
# would fail if this ran inside the default pass.
#
# tunnel.spec.js is included deliberately: in this mode it asserts the
# subdomain branch, which the default run never reaches.
test-e2e-wildcard:
	SWE_PUBLIC_HOSTNAME=lvh.me ./scripts/e2e-up.sh simple
	SWE_PUBLIC_HOSTNAME=lvh.me ./scripts/e2e-test.sh simple public-hostname.spec.js tunnel.spec.js \
		|| (./scripts/e2e-down.sh simple; exit 1)
	./scripts/e2e-down.sh simple

# Single-port tier: an instance TOLD it has one reachable port
# (SWE_SINGLE_PORT=1), with the proxy bands not even published by docker. Runs
# the whole default suite -- the specs that are meaningless there skip
# themselves on E2E_SINGLE_PORT -- plus single-port.spec.js, which asserts the
# proxy ports answer nothing at all.
test-e2e-single-port:
	./scripts/e2e-up.sh single-port
	./scripts/e2e-test.sh single-port $(E2E_ARGS) || (./scripts/e2e-down.sh single-port; exit 1)
	./scripts/e2e-down.sh single-port

# Team portal across three containers, where the owner's and the guest's can
# only reach the host's.
test-e2e-portal:
	./scripts/e2e-portal.sh $(E2E_ARGS)

test-e2e-llm:
	./scripts/e2e-up.sh simple
	E2E_LLM=1 ./scripts/e2e-test.sh simple $(E2E_ARGS) || (./scripts/e2e-down.sh simple; exit 1)
	./scripts/e2e-down.sh simple

# Host-native (dockerless) umbrella -- mirrors `test-e2e` for the no-Docker
# path. The harness self-contains init + up + assert + teardown (trap), so
# these just name the two run modes. Run manually / before releases; NOT part
# of `make test` (it boots a server + drives a real browser -> too heavy and
# flaky for the fast unit gate).
test-e2e-dockerless:
	./scripts/e2e-dockerless.sh

# Lighter smoke for runners without chromium / an agent CLI: asserts the
# dockerless contract + serving endpoints over curl, skips the Playwright tabs.
test-e2e-dockerless-smoke:
	E2E_SKIP_PLAYWRIGHT=1 ./scripts/e2e-dockerless.sh

# MCP-less dockerless (`--without-mcp`): no .mcp.json anywhere, and a live
# session's tools reached through the bundled `mcp` CLI over the server-launched
# proxy fleet's unix sockets. Needs chromium (the fleet only starts on a real
# session websocket), so it is not part of the smoke tier.
test-e2e-dockerless-mcpless:
	E2E_WITHOUT_MCP=1 ./scripts/e2e-dockerless.sh

# Agent View over a REMOTE browser-backend: allocation API, CDP forwarder,
# VNC proxy, vnc-ready, noVNC canvas, and chromium's localhost resolving back
# to the swe-swe host. Binary tier runs the dumped server directly (needs the
# display stack); image tier builds + runs docker/browser-backend (needs
# Docker) and is the genuine cross-namespace proof.
test-e2e-agent-view-remote:
	./scripts/e2e-agent-view-remote.sh

test-e2e-agent-view-remote-image:
	E2E_AV_BACKEND=image ./scripts/e2e-agent-view-remote.sh

# Same assertions, started through `swe-swe browser-backend` -- the standalone
# command a backend machine actually runs (no Docker, no checkout, no project).
# Adds the wrapper's own contract: payload extraction, the imposed :9333, and
# the inherited SWE_BIND/SWE_PORT/PORT it must ignore.
test-e2e-agent-view-remote-command:
	E2E_AV_BACKEND=command ./scripts/e2e-agent-view-remote.sh

# Reverse-tunnel tiers: the instance dials OUT (-agent-view-tunnel); zero
# inbound reachability needed. The -image variant is the genuine cross-netns
# no-inbound-route proof; the binary variant shares one loopback (smoke).
test-e2e-agent-view-remote-tunnel:
	E2E_AV_TUNNEL=1 ./scripts/e2e-agent-view-remote.sh

test-e2e-agent-view-remote-tunnel-image:
	E2E_AV_TUNNEL=1 E2E_AV_BACKEND=image ./scripts/e2e-agent-view-remote.sh

# --- Full pre-release suite ---
# One umbrella that runs everything sequentially, fail-fast, in cheapest-first
# order: fast unit gate -> containerized e2e (simple + compose Traefik) ->
# host-native dockerless e2e -> Agent View remote browser (binary tier).
# HEAVY and SLOW -- boots real containers and drives real browsers, and the
# agent-view step needs a display stack. Deliberately NOT part of `make test`
# (the fast unit gate). Mirrors the /swe-swe:test-full-e2e slash command.
# Run before releases. Prerequisites run left-to-right and stop at the first
# failure, so a late agent-view failure still means the earlier tiers passed.
test-full-e2e: test test-e2e test-e2e-single-port test-e2e-wildcard test-e2e-portal test-e2e-dockerless test-e2e-dockerless-mcpless test-e2e-agent-view-remote test-e2e-agent-view-remote-command test-e2e-agent-view-remote-tunnel
	@echo "✓ full e2e suite passed (unit + container e2e + dockerless + agent-view-remote)"

# --- Manual tunnel-mode test ---
# Spins up a real swe-swe container in tunnel mode against
# $$TUNNEL_SERVER_URL (required). Set it in .swe-swe/env (gitignored) or
# export it before running. Exercises the {{IF TUNNEL}} branch of the
# Dockerfile end-to-end: go install of swe-swe-tunnel + supervisor spawn
# + register_ok. Tear down with: make tunnel-down-manual.
tunnel-up-manual:
	./scripts/tunnel-up-manual.sh

tunnel-down-manual:
	./scripts/tunnel-down-manual.sh

clean:
	rm -rf ./dist

# swe-swe convenience targets
SWE_SWE_PATH ?= ./tmp
SWE_SWE_GOOS := $(shell go env GOOS)
SWE_SWE_GOARCH := $(shell go env GOARCH)
SWE_SWE_EXT := $(if $(filter windows,$(SWE_SWE_GOOS)),.exe,)
SWE_SWE_CLI := ./dist/swe-swe.$(SWE_SWE_GOOS)-$(SWE_SWE_GOARCH)$(SWE_SWE_EXT)

$(SWE_SWE_CLI): build-cli

swe-swe-init: $(SWE_SWE_CLI)
	$(SWE_SWE_CLI) init --project-directory $(SWE_SWE_PATH)

swe-swe-test: swe-swe-init
	cd $(SWE_SWE_PATH) && docker-compose -f .swe-swe/docker-compose.yml config > /dev/null
	@echo "✓ docker-compose.yml is valid"
	@test -f $(SWE_SWE_PATH)/.swe-swe/Dockerfile && echo "✓ Dockerfile exists"
	@test -f $(SWE_SWE_PATH)/.swe-swe/traefik-dynamic.yml && echo "✓ traefik-dynamic.yml exists"
	@test -d $(SWE_SWE_PATH)/.swe-swe/swe-swe-server && echo "✓ swe-swe-server source exists"
	@test -d $(SWE_SWE_PATH)/.swe-swe/home && echo "✓ home directory exists"
	cd $(SWE_SWE_PATH) && docker-compose -f .swe-swe/docker-compose.yml build --no-cache
	@echo "✓ docker-compose build successful"

swe-swe-run: swe-swe-init
	$(SWE_SWE_CLI) run --project-directory $(SWE_SWE_PATH)

swe-swe-stop: $(SWE_SWE_CLI)
	$(SWE_SWE_CLI) stop --project-directory $(SWE_SWE_PATH)

swe-swe-clean:
	rm -rf $(SWE_SWE_PATH)/.swe-swe

# DigitalOcean Packer build target
deploy/digitalocean: build
	$(MAKE) -C deploy/digitalocean build \
		REGION="$(REGION)" \
		DROPLET_SIZE="$(DROPLET_SIZE)" \
		INIT_FLAGS="$(INIT_FLAGS)" \
		IMAGE_NAME="$(IMAGE_NAME)" \
		SWE_SWE_PASSWORD="$(SWE_SWE_PASSWORD)" \
		ENABLE_HARDENING="$(ENABLE_HARDENING)" \
		$(if $(GIT_CLONE_URL), GIT_CLONE_URL="$(GIT_CLONE_URL)")

GIT_COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
BUILD_TIME := $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
VERSION := $(shell git describe --tags --exact-match 2>/dev/null || echo "dev")
LDFLAGS := -X main.Version=$(VERSION) -X main.GitCommit=$(GIT_COMMIT) -X main.BuildTime=$(BUILD_TIME)

build-cli: dockerless-payload
	@rm -f cmd/swe-swe/templates/host/swe-swe-server/go.mod cmd/swe-swe/templates/host/swe-swe-server/go.sum
	mkdir -p ./dist
	GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o ./dist/swe-swe.linux-amd64 ./cmd/swe-swe
	GOOS=linux GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o ./dist/swe-swe.linux-arm64 ./cmd/swe-swe
	GOOS=darwin GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o ./dist/swe-swe.darwin-amd64 ./cmd/swe-swe
	GOOS=darwin GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o ./dist/swe-swe.darwin-arm64 ./cmd/swe-swe
	GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o ./dist/swe-swe.windows-amd64.exe ./cmd/swe-swe
	GOOS=windows GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o ./dist/swe-swe.windows-arm64.exe ./cmd/swe-swe
	@$(PRUNE_GO_CACHE)

# Golden file generation for testing
GOLDEN_TESTDATA := ./cmd/swe-swe/testdata/golden

# The golden files contain the path /tmp/swe-swe-golden, so every checkout has to
# use that one symlink: a second run waits for the first instead of moving it.
golden-update: build-cli
	@scripts/with-lock.sh /tmp/swe-swe-golden.lock $(MAKE) _golden-update

_golden-update:
	@rm -rf /tmp/swe-swe-golden
	@ln -sfn $(abspath $(GOLDEN_TESTDATA)) /tmp/swe-swe-golden
	@$(MAKE) _golden-variant NAME=default FLAGS=
	@$(MAKE) _golden-variant NAME=claude-only FLAGS="--agents claude"
	@$(MAKE) _golden-variant NAME=aider-only FLAGS="--agents aider"
	@$(MAKE) _golden-variant NAME=goose-only FLAGS="--agents goose"
	@$(MAKE) _golden-variant NAME=opencode-only FLAGS="--agents opencode"
	@$(MAKE) _golden-variant NAME=pi-only FLAGS="--agents pi"
	@$(MAKE) _golden-variant NAME=nodejs-agents FLAGS="--agents claude,gemini,codex"
	@$(MAKE) _golden-variant NAME=exclude-aider FLAGS="--exclude-agents aider"
	@$(MAKE) _golden-variant NAME=with-apt FLAGS="--apt-get-install vim,curl"
	@$(MAKE) _golden-variant NAME=with-npm FLAGS="--npm-install typescript"
	@$(MAKE) _golden-variant NAME=with-both-packages FLAGS="--apt-get-install vim --npm-install typescript"
	@$(MAKE) _golden-variant NAME=with-docker FLAGS="--with-docker"
	@$(MAKE) _golden-variant NAME=with-slash-commands FLAGS="--agents all --with-slash-commands ck@https://github.com/choonkeat/slash-commands.git"
	@$(MAKE) _golden-variant NAME=with-slash-commands-multi FLAGS='--agents all --with-slash-commands "ck@https://github.com/choonkeat/slash-commands.git https://github.com/org/team-cmds.git"'
	@$(MAKE) _golden-variant NAME=with-slash-commands-claude-only FLAGS="--agents claude --with-slash-commands ck@https://github.com/choonkeat/slash-commands.git"
	@$(MAKE) _golden-variant NAME=with-slash-commands-codex-only FLAGS="--agents codex --with-slash-commands ck@https://github.com/choonkeat/slash-commands.git"
	@$(MAKE) _golden-variant NAME=with-slash-commands-no-alias FLAGS="--agents all --with-slash-commands https://github.com/choonkeat/slash-commands.git"
	@$(MAKE) _golden-variant NAME=with-slash-commands-claude-codex FLAGS="--agents claude,codex --with-slash-commands ck@https://github.com/choonkeat/slash-commands.git"
	@$(MAKE) _golden-variant NAME=with-slash-commands-opencode-only FLAGS="--agents opencode --with-slash-commands ck@https://github.com/choonkeat/slash-commands.git"
	@$(MAKE) _golden-variant NAME=with-slash-commands-pi-only FLAGS="--agents pi --with-slash-commands ck@https://github.com/choonkeat/slash-commands.git"
	@$(MAKE) _golden-variant NAME=with-slash-commands-claude-opencode FLAGS="--agents claude,opencode --with-slash-commands ck@https://github.com/choonkeat/slash-commands.git"
	@$(MAKE) _golden-variant NAME=with-skills FLAGS="--agents all --with-skills eng@https://github.com/mattpocock/skills.git"
	@$(MAKE) _golden-variant NAME=with-skills-multi FLAGS='--agents all --with-skills "eng@https://github.com/mattpocock/skills.git https://github.com/org/skills.git"'
	@$(MAKE) _golden-variant NAME=with-skills-no-alias FLAGS="--agents all --with-skills https://github.com/mattpocock/skills.git"
	@$(MAKE) _golden-variant NAME=with-skills-and-slash FLAGS="--agents all --with-slash-commands ck@https://github.com/choonkeat/slash-commands.git --with-skills eng@https://github.com/mattpocock/skills.git"
	@$(MAKE) _golden-variant NAME=with-ssl-selfsign FLAGS="--ssl=selfsign"
	@$(MAKE) _golden-variant NAME=with-ssl-letsencrypt FLAGS="--ssl=letsencrypt@google.com --email=admin@example.com"
	@$(MAKE) _golden-variant NAME=with-ssl-letsencrypt-staging FLAGS="--ssl=letsencrypt-staging@google.com --email=admin@example.com"
	@$(MAKE) _golden-variant NAME=with-copy-home-paths FLAGS="--copy-home-paths .gitconfig,.ssh"
	@$(MAKE) _golden-variant NAME=with-terminal-font FLAGS="--terminal-font-size 16 --terminal-font-family 'JetBrains Mono'"
	@$(MAKE) _golden-variant NAME=with-status-bar-font FLAGS="--status-bar-font-size 14 --status-bar-font-family monospace"
	@$(MAKE) _golden-variant NAME=with-repos-dir FLAGS="--repos-dir /data/repos"
	@$(MAKE) _golden-variant NAME=with-proxy-port-offset FLAGS="--proxy-port-offset 50000"
	@$(MAKE) _golden-variant NAME=runtime-container FLAGS="--runtime=container"
	@$(MAKE) _golden-variant NAME=runtime-container-with-docker-socket FLAGS="--runtime=container-with-docker-socket"
	@$(MAKE) _golden-variant NAME=runtime-invalid FLAGS="--runtime=vm"
	@$(MAKE) _golden-variant NAME=runtime-conflict-legacy FLAGS="--runtime=container --dockerless"
	@$(MAKE) _golden-variant NAME=without-mcp-container FLAGS="--runtime=container --without-mcp"
	@$(MAKE) _golden-variant NAME=with-mcp-apps FLAGS="--with-mcp-apps"
	@$(MAKE) _golden-variant NAME=tunnel-mode FLAGS="--tunnel-server-url https://tunnel.example.com"
	@$(MAKE) _golden-variant NAME=tunnel-mode-unique FLAGS="--tunnel-server-url https://tunnel.example.com --tunnel-unique myproject123"
	@$(MAKE) _golden-variant NAME=tunnel-mode-mtls FLAGS="--tunnel-server-url https://tunnel.example.com --tunnel-client-cert /etc/swe-swe-tunnel/client.crt"
	@$(MAKE) _golden-variant NAME=tunnel-mode-local-ports FLAGS="--tunnel-server-url https://tunnel.example.com --tunnel-local-ports"
	@$(MAKE) _golden-variant NAME=single-port FLAGS="--single-port"
	@$(MAKE) _golden-variant NAME=single-port-ssl FLAGS="--single-port --ssl selfsign"
	@$(MAKE) _golden-certs-no-certs
	@$(MAKE) _golden-certs-node-extra-ca-certs
	@$(MAKE) _golden-certs-ssl-cert-file
	@$(MAKE) _golden-previous-init-flags-reuse
	@$(MAKE) _golden-variant NAME=previous-init-flags-reuse-no-config FLAGS="--previous-init-flags=reuse"
	@$(MAKE) _golden-previous-init-flags-ignore
	@$(MAKE) _golden-variant NAME=previous-init-flags-ignore-claude FLAGS="--previous-init-flags=ignore --agents=claude"
	@$(MAKE) _golden-variant NAME=previous-init-flags-invalid FLAGS="--previous-init-flags=invalid"
	@$(MAKE) _golden-previous-init-flags-reuse-with-override
	@$(MAKE) _golden-previous-init-flags-reuse-tunnel
	@$(MAKE) _golden-already-initialized
	@$(MAKE) _golden-init-ask
	@# Normalize TLS files to avoid flip-flopping due to random cert generation
	@find $(GOLDEN_TESTDATA) -name "server.crt" -exec cp $(GOLDEN_TESTDATA)/../standard-tls/server.crt {} \;
	@find $(GOLDEN_TESTDATA) -name "server.key" -exec cp $(GOLDEN_TESTDATA)/../standard-tls/server.key {} \;
	@# Normalize GitCommit in main.go to avoid flip-flopping due to changing git SHA
	@find $(GOLDEN_TESTDATA) -path "*/swe-swe-server/main.go" -exec sed -i 's/GitCommit = "[^"]*"/GitCommit = "GOLDEN_TEST"/' {} \;
	@rm -f /tmp/swe-swe-golden
	@echo "Golden files updated in $(GOLDEN_TESTDATA)"

_golden-variant:
	@rm -rf $(GOLDEN_TESTDATA)/$(NAME)/home $(GOLDEN_TESTDATA)/$(NAME)/target
	@mkdir -p $(GOLDEN_TESTDATA)/$(NAME)/home $(GOLDEN_TESTDATA)/$(NAME)/target
	@unset NODE_EXTRA_CA_CERTS SSL_CERT_FILE NODE_EXTRA_CA_CERTS_BUNDLE && \
	HOME=/tmp/swe-swe-golden/$(NAME)/home $(SWE_SWE_CLI) init $(FLAGS) --project-directory /tmp/swe-swe-golden/$(NAME)/target \
		2> $(GOLDEN_TESTDATA)/$(NAME)/stderr.txt || true

# Multi-step golden test: init with flags, then reuse to verify config is restored
_golden-previous-init-flags-reuse:
	@rm -rf $(GOLDEN_TESTDATA)/previous-init-flags-reuse/home $(GOLDEN_TESTDATA)/previous-init-flags-reuse/target
	@mkdir -p $(GOLDEN_TESTDATA)/previous-init-flags-reuse/home $(GOLDEN_TESTDATA)/previous-init-flags-reuse/target
	@unset NODE_EXTRA_CA_CERTS SSL_CERT_FILE NODE_EXTRA_CA_CERTS_BUNDLE && \
	HOME=/tmp/swe-swe-golden/previous-init-flags-reuse/home $(SWE_SWE_CLI) init --agents=claude --with-docker --project-directory /tmp/swe-swe-golden/previous-init-flags-reuse/target \
		2> /dev/null || true
	@unset NODE_EXTRA_CA_CERTS SSL_CERT_FILE NODE_EXTRA_CA_CERTS_BUNDLE && \
	HOME=/tmp/swe-swe-golden/previous-init-flags-reuse/home $(SWE_SWE_CLI) init --previous-init-flags=reuse --project-directory /tmp/swe-swe-golden/previous-init-flags-reuse/target \
		2> $(GOLDEN_TESTDATA)/previous-init-flags-reuse/stderr.txt || true

# Multi-step golden test: init with flags, then ignore to verify config is overwritten
_golden-previous-init-flags-ignore:
	@rm -rf $(GOLDEN_TESTDATA)/previous-init-flags-ignore/home $(GOLDEN_TESTDATA)/previous-init-flags-ignore/target
	@mkdir -p $(GOLDEN_TESTDATA)/previous-init-flags-ignore/home $(GOLDEN_TESTDATA)/previous-init-flags-ignore/target
	@HOME=/tmp/swe-swe-golden/previous-init-flags-ignore/home $(SWE_SWE_CLI) init --agents=claude --project-directory /tmp/swe-swe-golden/previous-init-flags-ignore/target \
		2> /dev/null || true
	@HOME=/tmp/swe-swe-golden/previous-init-flags-ignore/home $(SWE_SWE_CLI) init --previous-init-flags=ignore --agents=aider --project-directory /tmp/swe-swe-golden/previous-init-flags-ignore/target \
		2> $(GOLDEN_TESTDATA)/previous-init-flags-ignore/stderr.txt || true

# Multi-step golden test: init twice to test "already initialized" error
_golden-already-initialized:
	@rm -rf $(GOLDEN_TESTDATA)/already-initialized/home $(GOLDEN_TESTDATA)/already-initialized/target
	@mkdir -p $(GOLDEN_TESTDATA)/already-initialized/home $(GOLDEN_TESTDATA)/already-initialized/target
	@HOME=/tmp/swe-swe-golden/already-initialized/home $(SWE_SWE_CLI) init --agents=claude --project-directory /tmp/swe-swe-golden/already-initialized/target \
		2> /dev/null || true
	@HOME=/tmp/swe-swe-golden/already-initialized/home $(SWE_SWE_CLI) init --project-directory /tmp/swe-swe-golden/already-initialized/target \
		2> $(GOLDEN_TESTDATA)/already-initialized/stderr.txt || true

# Multi-step golden test: init with flags, then reuse with override to verify patching
_golden-previous-init-flags-reuse-with-override:
	@rm -rf $(GOLDEN_TESTDATA)/previous-init-flags-reuse-with-override/home $(GOLDEN_TESTDATA)/previous-init-flags-reuse-with-override/target
	@mkdir -p $(GOLDEN_TESTDATA)/previous-init-flags-reuse-with-override/home $(GOLDEN_TESTDATA)/previous-init-flags-reuse-with-override/target
	@unset NODE_EXTRA_CA_CERTS SSL_CERT_FILE NODE_EXTRA_CA_CERTS_BUNDLE && \
	HOME=/tmp/swe-swe-golden/previous-init-flags-reuse-with-override/home $(SWE_SWE_CLI) init --agents=claude --with-docker --project-directory /tmp/swe-swe-golden/previous-init-flags-reuse-with-override/target \
		2> /dev/null || true
	@unset NODE_EXTRA_CA_CERTS SSL_CERT_FILE NODE_EXTRA_CA_CERTS_BUNDLE && \
	HOME=/tmp/swe-swe-golden/previous-init-flags-reuse-with-override/home $(SWE_SWE_CLI) init --previous-init-flags=reuse --ssl=selfsign --project-directory /tmp/swe-swe-golden/previous-init-flags-reuse-with-override/target \
		2> $(GOLDEN_TESTDATA)/previous-init-flags-reuse-with-override/stderr.txt || true

# Multi-step golden test: init with tunnel flags, then reuse to verify the
# tunnel server URL and client cert are restored (regression: reuse used to
# drop both tunnel fields).
_golden-previous-init-flags-reuse-tunnel:
	@rm -rf $(GOLDEN_TESTDATA)/previous-init-flags-reuse-tunnel/home $(GOLDEN_TESTDATA)/previous-init-flags-reuse-tunnel/target
	@mkdir -p $(GOLDEN_TESTDATA)/previous-init-flags-reuse-tunnel/home $(GOLDEN_TESTDATA)/previous-init-flags-reuse-tunnel/target
	@unset NODE_EXTRA_CA_CERTS SSL_CERT_FILE NODE_EXTRA_CA_CERTS_BUNDLE && \
	HOME=/tmp/swe-swe-golden/previous-init-flags-reuse-tunnel/home $(SWE_SWE_CLI) init --agents=claude --tunnel-server-url https://tunnel.example.com --tunnel-unique myproject123 --tunnel-client-cert /etc/swe-swe-tunnel/client.crt --project-directory /tmp/swe-swe-golden/previous-init-flags-reuse-tunnel/target \
		2> /dev/null || true
	@unset NODE_EXTRA_CA_CERTS SSL_CERT_FILE NODE_EXTRA_CA_CERTS_BUNDLE && \
	HOME=/tmp/swe-swe-golden/previous-init-flags-reuse-tunnel/home $(SWE_SWE_CLI) init --previous-init-flags=reuse --project-directory /tmp/swe-swe-golden/previous-init-flags-reuse-tunnel/target \
		2> $(GOLDEN_TESTDATA)/previous-init-flags-reuse-tunnel/stderr.txt || true

# Golden test: interactive init via --ask with piped stdin
_golden-init-ask:
	@rm -rf $(GOLDEN_TESTDATA)/init-ask/home $(GOLDEN_TESTDATA)/init-ask/target
	@mkdir -p $(GOLDEN_TESTDATA)/init-ask/home $(GOLDEN_TESTDATA)/init-ask/target
	@unset NODE_EXTRA_CA_CERTS SSL_CERT_FILE NODE_EXTRA_CA_CERTS_BUNDLE && \
	printf 'claude,codex\nn\n\n' | HOME=/tmp/swe-swe-golden/init-ask/home $(SWE_SWE_CLI) init --ask=/tmp/swe-swe-golden/init-ask/home/.swe-swe/projects/init-ask --project-directory /tmp/swe-swe-golden/init-ask/target \
		2> $(GOLDEN_TESTDATA)/init-ask/stderr.txt || true

# Certificate test variants: with and without enterprise certificates
_golden-certs-no-certs:
	@rm -rf $(GOLDEN_TESTDATA)/with-certs-no-certs/home $(GOLDEN_TESTDATA)/with-certs-no-certs/target
	@mkdir -p $(GOLDEN_TESTDATA)/with-certs-no-certs/home $(GOLDEN_TESTDATA)/with-certs-no-certs/target
	@unset NODE_EXTRA_CA_CERTS SSL_CERT_FILE NODE_EXTRA_CA_CERTS_BUNDLE && \
	HOME=/tmp/swe-swe-golden/with-certs-no-certs/home $(SWE_SWE_CLI) init --project-directory /tmp/swe-swe-golden/with-certs-no-certs/target \
		2> $(GOLDEN_TESTDATA)/with-certs-no-certs/stderr.txt || true

_golden-certs-node-extra-ca-certs:
	@rm -rf $(GOLDEN_TESTDATA)/with-certs-node-extra-ca-certs/home $(GOLDEN_TESTDATA)/with-certs-node-extra-ca-certs/target
	@mkdir -p $(GOLDEN_TESTDATA)/with-certs-node-extra-ca-certs/home $(GOLDEN_TESTDATA)/with-certs-node-extra-ca-certs/target
	@mkdir -p /tmp/swe-swe-test-certs && \
	echo "-----BEGIN CERTIFICATE-----" > /tmp/swe-swe-test-certs/test.pem && \
	echo "test certificate content" >> /tmp/swe-swe-test-certs/test.pem && \
	echo "-----END CERTIFICATE-----" >> /tmp/swe-swe-test-certs/test.pem && \
	NODE_EXTRA_CA_CERTS=/tmp/swe-swe-test-certs/test.pem \
	HOME=/tmp/swe-swe-golden/with-certs-node-extra-ca-certs/home $(SWE_SWE_CLI) init --project-directory /tmp/swe-swe-golden/with-certs-node-extra-ca-certs/target \
		2> $(GOLDEN_TESTDATA)/with-certs-node-extra-ca-certs/stderr.txt || true

_golden-certs-ssl-cert-file:
	@rm -rf $(GOLDEN_TESTDATA)/with-certs-ssl-cert-file/home $(GOLDEN_TESTDATA)/with-certs-ssl-cert-file/target
	@mkdir -p $(GOLDEN_TESTDATA)/with-certs-ssl-cert-file/home $(GOLDEN_TESTDATA)/with-certs-ssl-cert-file/target
	@mkdir -p /tmp/swe-swe-test-certs && \
	echo "-----BEGIN CERTIFICATE-----" > /tmp/swe-swe-test-certs/test.pem && \
	echo "test certificate content" >> /tmp/swe-swe-test-certs/test.pem && \
	echo "-----END CERTIFICATE-----" >> /tmp/swe-swe-test-certs/test.pem && \
	SSL_CERT_FILE=/tmp/swe-swe-test-certs/test.pem \
	HOME=/tmp/swe-swe-golden/with-certs-ssl-cert-file/home $(SWE_SWE_CLI) init --project-directory /tmp/swe-swe-golden/with-certs-ssl-cert-file/target \
		2> $(GOLDEN_TESTDATA)/with-certs-ssl-cert-file/stderr.txt || true

# npm distribution targets
build-platforms:
	bash scripts/build-platforms.sh

publish-dry: build-platforms
	DRY_RUN=true bash scripts/publish.sh

publish: build-platforms
	DRY_RUN=false bash scripts/publish.sh

docs:
	$(MAKE) -C tdspec docs

bump:
	@if [ -z "$(NEW_VERSION)" ]; then echo "Usage: make bump NEW_VERSION=x.y.z"; exit 1; fi
	@node -e 'var fs=require("fs"),p=JSON.parse(fs.readFileSync("package.json","utf8"));p.version="$(NEW_VERSION)";Object.keys(p.optionalDependencies||{}).forEach(function(d){p.optionalDependencies[d]="$(NEW_VERSION)"});fs.writeFileSync("package.json",JSON.stringify(p,null,2)+"\n")'
	@echo "Updated package.json to $(NEW_VERSION)"
	$(MAKE) docs
	$(MAKE) build golden-update
