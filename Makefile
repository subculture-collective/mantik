SHELL := /usr/bin/env bash
.DEFAULT_GOAL := help
.NOTPARALLEL: verify

.PHONY: help verify fmt lint test compose-config open-pilot-check

help: ## Show available commands
	@awk 'BEGIN {FS = ":.*##"; printf "Commands:\n"} /^[a-zA-Z0-9_-]+:.*##/ {printf "  %-18s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

verify: fmt-check lint test web-types-check web build compose-config open-pilot-check pilot-check backtesting-contract-check kalshi-forward-check recovery-contract-check release-preflight-check rehearsal-check model-outage-check spy-check-contract-check install-check ## Run all checks

fmt: ## Format Go files
	@find cmd internal migrations research/options scripts/testshard scripts/spycheck scripts/gatecheck scripts/capitalcheck scripts/kalshicheck scripts/webtypes -name '*.go' -print0 | xargs -0 -r gofmt -w

lint: ## Run Go vet
	go vet ./...

test: ## Run Go tests
	go test ./...

compose-config: ## Validate Docker Compose if present
	@if [ -f docker-compose.yml ]; then docker compose config --quiet; else echo 'skip compose config'; fi

open-pilot-check: ## Check all issue forms and label definitions
	@set -e; for form in task bug feature docs ready; do \
		test -f .gitea/ISSUE_TEMPLATE/open-pilot-$$form.yaml; \
		grep -q 'Test Command' .gitea/ISSUE_TEMPLATE/open-pilot-$$form.yaml; \
	done
	@grep -q 'status:needs-review' .gitea/ISSUE_TEMPLATE/open-pilot-task.yaml
	@! grep -Eq '^ *- ready-for-agent$$|^ *- agent:queued$$' .gitea/ISSUE_TEMPLATE/open-pilot-task.yaml
	@grep -q 'agent:queued' .gitea/ISSUE_TEMPLATE/open-pilot-ready.yaml
	@test -f docs/reference/open-pilot-labels.yaml

.PHONY: fmt-check
fmt-check: ## Check formatting without changing sources
	@set -e; unformatted=$$(find cmd internal migrations research/options scripts/testshard scripts/spycheck scripts/gatecheck scripts/capitalcheck scripts/kalshicheck scripts/webtypes -name '*.go' -print0 | xargs -0 -r gofmt -l); \
	if [ -n "$$unformatted" ]; then printf '%s\n' "$$unformatted"; exit 1; fi

.PHONY: compose-build
compose-build: ## Build local container images without starting services
	docker compose build

.PHONY: web build install install-service demo test-race test-race-cli test-race-other test-race-service test-integration
web: ## Check and build the web app into internal/web/dist (needs Node and pnpm from mise.toml)
	cd web && pnpm install --frozen-lockfile && pnpm typecheck && pnpm lint && pnpm test && pnpm build

# The browser checks (web/e2e) are not part of `make verify`: they need a
# browser, which `pnpm exec playwright install` downloads into
# ~/.cache/ms-playwright. CI runs them in their own job (mirror-ci.yml).
# Set WEB_E2E_INSTALL=--with-deps in CI to install Chromium's system libraries.
WEB_E2E_INSTALL ?=

.PHONY: web-e2e
web-e2e: ## Run the browser checks of `mantik web` against a fake service (needs Chromium; not part of verify)
	cd web && pnpm install --frozen-lockfile && pnpm build
	go build -trimpath -o bin/mantik ./cmd/mantik
	cd web && pnpm exec playwright install $(WEB_E2E_INSTALL) chromium
	cd web && MANTIK_BIN=$(CURDIR)/bin/mantik pnpm e2e

WEB_TYPES_OUT ?= web/src/api/types.gen.ts

.PHONY: web-types web-types-check
web-types: ## Regenerate web/src/api/types.gen.ts from the Go types the terminal app reads (tygo, pinned in go.mod)
	go tool tygo generate --config tygo.yaml
	go run ./scripts/webtypes -config tygo.yaml -out $(WEB_TYPES_OUT)

web-types-check: ## Fail when web/src/api/types.gen.ts differs from what the Go types generate (writes nothing in the tree)
	@set -e; tmp=$$(mktemp); \
	$(MAKE) --no-print-directory web-types WEB_TYPES_OUT="$$tmp" >/dev/null || { status=$$?; rm -f "$$tmp"; exit $$status; }; \
	if diff -u web/src/api/types.gen.ts "$$tmp"; then rm -f "$$tmp"; else rm -f "$$tmp"; echo 'web/src/api/types.gen.ts is out of date: run make web-types and commit the result'; exit 1; fi

build: web ## Build the web app, then the Mantik CLI/service with it embedded
	go build -trimpath -o bin/mantik ./cmd/mantik

PREFIX ?= $(HOME)/.local

install: build ## Install bin/mantik onto PATH as `mantik` (PREFIX defaults to ~/.local)
	mkdir -p $(PREFIX)/bin
	install -m 0755 bin/mantik $(PREFIX)/bin/mantik

install-service: ## One-command install: long-running service + `mantik` CLI (scripts/install.sh)
	./scripts/install.sh

.PHONY: update
update: ## Update this host: pull, back up, rebuild the service and CLI, restart the units that run it (scripts/update.sh)
	./scripts/update.sh

demo: build ## Run the synthetic paper lifecycle without dependencies
	./bin/mantik demo

# Storage exceeds one package alarm on slower shared runners. Every case still
# runs once, with race detection and a separate 30-minute alarm per group.
test-race: test-race-other test-race-service test-race-cli ## Verify concurrent operation with the race detector
	go run ./scripts/testshard -race -parts=2 ./internal/storage

test-race-other: ## Race-check packages except CLI, service, and grouped storage suites
	@set -e -o pipefail; packages=$$(go list ./... | awk '!/\/internal\/(cli|service|storage)$$/'); \
	go test -race -timeout=30m $$packages

test-race-service: ## Race-check the service package independently
	go test -race -timeout=30m ./internal/service

test-race-cli: ## Race-check the CLI package
	go test -race -timeout=30m ./internal/cli

test-integration: ## Verify persistence using a new disposable PostgreSQL container
	python3 scripts/test-integration.py

.PHONY: pilot-check
pilot-check: ## Check pilot resource and evidence guards without starting Docker
	python3 -m unittest discover -s scripts -p 'test_pilot.py'

.PHONY: backtesting-contract-check
backtesting-contract-check: ## Check external fixture transport/comparison rules without installing libraries
	python3 -m unittest discover -s research/backtesting -p 'test_adapter.py'

.PHONY: kalshi-forward-check
kalshi-forward-check: ## Check the forward scoring of poll and news forecasts without network access
	python3 -m unittest discover -s research/kalshiforward -p 'test_forward.py'

.PHONY: recovery-contract-check
recovery-contract-check: ## Check restored-owner proof, target guards and recovery drill helpers without Docker or a broker
	python3 -m unittest discover -s scripts -p 'test_recovery*.py'

.PHONY: release-preflight-check
release-preflight-check: ## Check source/image preflight guards without starting Docker
	python3 -m unittest discover -s scripts -p 'test_release_preflight.py'

.PHONY: rehearsal-check install-check
install-check: ## Check the one-command installer contract without installing anything
	python3 -m unittest discover -s scripts -p 'test_install.py'
	python3 -m unittest discover -s scripts -p 'test_update.py'
	python3 -m unittest discover -s scripts -p 'test_cleanup.py'
	python3 -m unittest discover -s scripts -p 'test_release_workflow.py'
	python3 -m unittest discover -s scripts -p 'test_web_build.py'

rehearsal-check: ## Check isolated model outage and rehearsal cleanup without external services
	python3 -m unittest discover -s scripts -p 'test_rehearsal*.py'
	python3 -m unittest discover -s scripts -p 'test_runtime_rehearsal.py'

.PHONY: model-outage-check
model-outage-check: ## Check the local model-outage tool without provider access
	python3 -m unittest discover -s scripts -p 'test_model_outage.py'

.PHONY: spy-check-contract-check
spy-check-contract-check: ## Check independent SPY normalization without provider access
	python3 -m unittest discover -s scripts/spycheck -p 'test_*.py'
