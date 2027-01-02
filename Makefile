# Prerequisites:
#   - Go 1.25+
#   - sqlc (go install github.com/sqlc-dev/sqlc/cmd/sqlc@v1.30.0)
#   - golang-migrate (brew install golang-migrate)
#   - CompileDaemon for `make dev` (go install github.com/githubnemo/CompileDaemon@latest)
#
# Database:
#   Targets that touch the database read DATABASE_URL from .env.development
#   (and .env.local if present). Start Postgres via `make db` or point
#   DATABASE_URL at any Postgres you already have running.

.PHONY: generate generate-statusline generate-inference-policy check-inference-policy generate-candidate-requirements check-candidate-requirements inference-boundary generate-agent-guides check-agent-guides check-docs build test test-verbose test-statusline install-test-deps setup-install-tests test-install smoke initdb migrate-up migrate-down migrate-create seed setup full-setup db dev check fmt vet precommit install-hooks help install-cc uninstall-cc up up-hmm down down-hmm logs

# Load DATABASE_URL from .env files (matches docker-compose defaults).
SAFE_AGENT_GOALS := doctor check-plan check-changed smoke setup-docs
ifneq ($(filter $(SAFE_AGENT_GOALS),$(MAKECMDGOALS)),)
ifneq ($(filter-out $(SAFE_AGENT_GOALS),$(MAKECMDGOALS)),)
$(error Run agent/smoke targets separately from targets that load developer env files)
endif
endif
ifneq ($(filter-out $(SAFE_AGENT_GOALS),$(or $(MAKECMDGOALS),help)),)
-include .env.development
-include .env.local
export
endif

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  %-20s %s\n", $$1, $$2}'

generate: generate-statusline generate-inference-policy generate-candidate-requirements ## Regenerate all generated files (SQLC + statusline prices + inference policy + candidate requirements)
	cd db && sqlc generate

generate-statusline: ## Sync cc-statusline.sh prices block from pricing.go
	go run ./cmd/genprices

generate-inference-policy: ## Generate static inference-policy Markdown and JSON
	go run ./cmd/geninferencepolicy

check-inference-policy: ## Check that generated inference-policy projections are current
	go run ./cmd/geninferencepolicy --check

generate-candidate-requirements: ## Generate the Router candidate requirements declaration
	go run ./cmd/gencandidaterequirements

check-candidate-requirements: ## Check that the Router candidate requirements declaration is current
	go run ./cmd/gencandidaterequirements --check

inference-boundary: check-inference-policy ## Reject new inference/provider bypasses and stale policy docs
	go test ./internal/router/policy ./internal/architecture

arch-ratchet: ## Fail if this branch grows functions or files past the size and complexity limits (BASE=origin/main)
	go run ./scripts/arch_ratchet -base $(or $(BASE),origin/main)

generate-agent-guides: ## Generate AGENTS.md mirrors from authoritative CLAUDE.md guides
	@python3 scripts/generate_agent_guides.py

check-agent-guides: ## Check that generated AGENTS.md mirrors are current
	@python3 scripts/generate_agent_guides.py --check

.PHONY: setup-docs
DOCS_ENV := scripts/.venv/docs
setup-docs: scripts/requirements-docs.txt
	@if ! $(DOCS_ENV)/bin/python -m pip --version >/dev/null 2>&1; then \
		"$(realpath $(shell command -v python3))" -m venv --clear $(DOCS_ENV); \
	fi
	$(DOCS_ENV)/bin/python -m pip install --disable-pip-version-check --only-binary=:all: --require-hashes -r $<

check-docs: setup-docs ## Check repository-local documentation links, skill paths, symbols, and index
	@$(DOCS_ENV)/bin/python scripts/check_docs.py
	@$(DOCS_ENV)/bin/python -m unittest scripts/test_check_docs.py scripts/test_weave_checks_pin.py

build: ## Typecheck the entire module
	go build -o /dev/null ./...

test: ## Run all tests
	go test ./...

test-verbose: ## Run all tests with verbose output
	go test -v ./...

test-statusline: ## Run the cc-statusline.sh regression tests (offline)
	@bash install/tests/cc-statusline_test.sh
	@bash install/tests/context-status_test.sh

INSTALL_NPM_INSTALL = npm ci --prefix install/npm --ignore-scripts --no-audit --no-fund
INSTALL_NPM_ENSURE = npm ls --prefix install/npm --depth=0 >/dev/null 2>&1 || $(INSTALL_NPM_INSTALL)

install-test-deps: ## Install npm dependencies if the installed tree is missing or stale
	@$(INSTALL_NPM_ENSURE)

setup-install-tests: ## Install npm dependencies before running offline installer tests
	@$(INSTALL_NPM_INSTALL)

test-install: install-test-deps ## Run offline installer regression tests
	@bash install/tests/jq_bootstrap_test.sh
	@bash install/tests/jq_compat_test.sh
	@bash install/tests/claude-status_test.sh
	@bash install/tests/codex_install_test.sh
	@bash install/tests/build_skill_install_test.sh
	@bash install/tests/opencode_install_test.sh
	@bash install/tests/oauth_browser_test.sh
	@bash install/tests/copilot_install_test.sh
	@bash install/tests/antigravity_install_test.sh
	@bash install/tests/claude_desktop_install_test.sh
	@node --test install/tests/desktop_shim_test.js
	@python3 -m unittest discover -s install/pi-router/test -p 'test_*.py'
	@bash install/tests/codex-status_test.sh
	@bash install/tests/codex-toggle_test.sh
	@bash install/tests/key_reuse_test.sh
	@bash install/tests/install_verdict_test.sh
	@bash install/tests/attribution_uninstall_test.sh
	@bash install/tests/return_url_test.sh
	@bash install/tests/statusline_windows_path_test.sh
	@bash install/tests/subscription_cli_test.sh
	@bash install/tests/models_test.sh
	@bash install/tests/registry_test.sh
	@bash install/tests/packaging_test.sh
	@bash install/tests/tool_search_test.sh
	@bash install/tests/context_window_test.sh
	@bash install/tests/claude_weave_auto_test.sh
	@bash install/tests/client_events_test.sh
	@bash install/tests/beta_channel_test.sh
	@bash install/tests/device_signin_test.sh

embed-registry: ## Re-embed install/directives.tsv + registry.sh into install.sh
	@bash install/scripts/embed-registry.sh

smoke: ## Isolated, key-free record/replay smoke suite (replay-only by default)
	./scripts/smoke/run.sh

initdb: ## Create the database and router schema (idempotent)
	@go run ./cmd/initdb

migrate-up: initdb ## Apply all pending migrations
	migrate -path db/migrations \
		-database "$(DATABASE_URL)&search_path=router" up

migrate-down: ## Roll back the last migration
	migrate -path db/migrations \
		-database "$(DATABASE_URL)&search_path=router" down 1

migrate-create: ## Create a new migration (usage: make migrate-create NAME=add-foo)
	@if [ -z "$(NAME)" ]; then echo "Usage: make migrate-create NAME=add-foo"; exit 1; fi
	migrate create -ext sql -dir db/migrations $(NAME)

seed: ## Create a local dev installation + API key and print usage instructions
	go run ./cmd/seed

setup: migrate-up seed ## Bootstrap (host DB): init DB, run migrations, seed an API key

full-setup: generate-statusline ## Bootstrap router: docker compose + seed + interactively wire Claude Code
	@if [ -n "$(KEY)" ] && [ -n "$(BASE_URL)" ]; then \
		INSTALL_CMD='WEAVE_ROUTER_KEY="$(KEY)" ./install/install.sh --claude --base-url "$(BASE_URL)"'; \
		[ -n "$(SCOPE)" ] && INSTALL_CMD="$$INSTALL_CMD --scope $(SCOPE)"; \
		[ -n "$(DIR)" ] && INSTALL_CMD="$$INSTALL_CMD --dir $(DIR)"; \
		[ "$(NON_INTERACTIVE)" = "1" ] && INSTALL_CMD="$$INSTALL_CMD --non-interactive"; \
		echo "==> Wiring Claude Code → $(BASE_URL)..."; \
		eval "$$INSTALL_CMD"; \
	else \
		if [ -n "$(KEY)" ] || [ -n "$(BASE_URL)" ]; then \
			echo "error: KEY and BASE_URL must both be provided together."; \
			exit 1; \
		fi; \
		./install/spin "Building docker compose stack (postgres, migrate, server)" \
			docker compose up --build -d || exit 1; \
		./install/spin "Waiting for router /health" bash -c '\
			for i in $$(seq 1 60); do \
				curl -fsS --max-time 2 http://localhost:8080/health >/dev/null 2>&1 && exit 0; \
				sleep 1; \
			done; \
			echo "router did not become healthy within 60s. Tail with: make logs" >&2; \
			exit 1' || exit 1; \
		SEED_CAPTURE="$$(mktemp -t full-setup-seed.XXXXXX.log)"; \
		WEAVE_SPIN_CAPTURE="$$SEED_CAPTURE" ./install/spin "Seeding Weave Router API key" \
			docker compose run --rm seed || { rm -f "$$SEED_CAPTURE"; exit 1; }; \
		WEAVE_KEY=$$(grep -oE "^  rk_[a-zA-Z0-9_-]+$$" "$$SEED_CAPTURE" | head -1 | xargs); \
		rm -f "$$SEED_CAPTURE"; \
		if [ -z "$$WEAVE_KEY" ]; then \
			echo "error: failed to extract router key from seed output."; \
			exit 1; \
		fi; \
		echo "    key: $$WEAVE_KEY"; \
		echo ""; \
		WEAVE_ROUTER_KEY="$$WEAVE_KEY" ./install/install.sh --claude --base-url http://localhost:8080; \
		echo ""; \
		echo "Done. Router on http://localhost:8080. Share with teammates: make full-setup KEY=$$WEAVE_KEY BASE_URL=<reachable-url>"; \
	fi

db: ## Start the compose Postgres only (port 5433)
	docker compose up -d postgres
	@echo ""
	@echo "Postgres is running on localhost:5433."
	@echo "Add this to .env.local if not already set:"
	@echo '  DATABASE_URL=postgresql://router:router@localhost:5433/router?sslmode=disable'

dev: ## Run with hot-reload (CompileDaemon)
	CompileDaemon \
		-build="go build -o ./bin/server ./cmd/router" \
		-command="./bin/server" \
		-exclude-dir="vendor" \
		-exclude-dir=".vscode" \
		-exclude-dir="bin" \
		-exclude-dir=".venv" \
		-exclude-dir="__pycache__" \
		-exclude-dir=".pytest_cache" \
		-exclude-dir=".mypy_cache" \
		-exclude-dir=".ruff_cache" \
		-exclude-dir=".bench-cache" \
		-exclude-dir=".embedding-cache" \
		-exclude-dir="node_modules" \
		-exclude-dir="results" \
		-exclude-dir="logs" \
		-exclude-dir="assets" \
		-exclude-dir=".git" \
		-exclude-dir="eval" \
		-exclude-dir="scripts" \
		-exclude-dir="docs" \
		-exclude-dir=".local" \
		-exclude-dir="install" \
		-pattern="(.+\.go|.+\.sql)$$" \
		-graceful-kill=true \
		-log-prefix=false

up: ## Start the compose stack in the background on the stub HMM policy (no install.sh wiring)
	docker compose up --build -d

up-hmm: ## Local-dev only: start the stack with the frozen HMM sidecar on the legacy v4 lane head from ROUTER_POLICY_ENVIRONMENT (TODO: public v5 classifier package)
	docker compose -f docker-compose.yml -f sidecars/hmm/docker-compose.yml \
		--profile hmm build hmm-sidecar
	CLASSIFIER_IMAGE_DIGEST=$$(docker image inspect --format '{{.Id}}' \
		$$(docker compose -f docker-compose.yml -f sidecars/hmm/docker-compose.yml \
			--profile hmm config --images hmm-sidecar)) \
		docker compose -f docker-compose.yml -f sidecars/hmm/docker-compose.yml \
		--profile hmm up --build -d

down: ## Stop the compose stack, including the optional HMM sidecar (keeps the postgres volume)
	docker compose --profile hmm down

down-hmm: ## Stop the compose stack including the optional HMM sidecar
	docker compose -f docker-compose.yml -f sidecars/hmm/docker-compose.yml \
		--profile hmm down

logs: ## Tail the server logs
	docker compose logs -f server

install-cc: generate-statusline ## Wire only Claude Code at the local docker-compose router (assumes it's already running)
	./install/install.sh --claude --local

uninstall-cc: ## Remove the local Claude Code → router config
	./install/uninstall.sh

fmt: ## Check gofmt (fails on unformatted files)
	@UNFORMATTED=$$(gofmt -l .); \
	if [ -n "$$UNFORMATTED" ]; then \
		echo "error: Go files are not formatted. Run 'gofmt -w .'"; \
		echo "$$UNFORMATTED"; \
		exit 1; \
	fi

vet: ## Run go vet
	go vet ./...

precommit: inference-boundary fmt vet build test test-statusline test-install ## Fast pre-commit check (no codegen, no DB)

install-hooks: ## Install git pre-commit hook
	@HOOK_DIR=$$(git rev-parse --git-common-dir)/hooks; \
	mkdir -p "$$HOOK_DIR"; \
	cp scripts/pre-commit "$$HOOK_DIR/pre-commit"; \
	chmod +x "$$HOOK_DIR/pre-commit"; \
	echo "Pre-commit hook installed at $$HOOK_DIR/pre-commit"

check: check-agent-guides check-docs inference-boundary check-candidate-requirements generate fmt vet build test test-statusline test-install ## Local Go/codegen/installer checks; CI also validates integrations and component contracts
	@if ! git diff --quiet internal/sqlc/; then \
		echo "error: sqlc generation produced uncommitted changes"; \
		git diff internal/sqlc/; \
		exit 1; \
	fi
	@echo "All checks passed."

.PHONY: doctor check-plan check-changed arch-ratchet
doctor: ## Read-only agent prerequisite discovery (no services or cloud calls)
	python3 scripts/agent_checks.py doctor

check-plan: ## Print applicable suites including uncommitted changes (BASE=origin/main)
	python3 scripts/agent_checks.py plan --base $(or $(BASE),origin/main)

check-changed: ## Run local suites; report required integrations as blocked
	python3 scripts/agent_checks.py run --base $(or $(BASE),origin/main)
