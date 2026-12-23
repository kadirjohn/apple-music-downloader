# AMDL Platform — developer and operator entry points.
.PHONY: help build run migrate seed test test-race vet fmt web-install web-build web-typecheck web-test e2e compose-config compose-secrets compose-up compose-down verify

BIN := bin/platform
WEB := web

help: ## Show this help
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | sed 's/:.*## / — /'

build: ## Build the server binary
	go build -trimpath -o $(BIN) ./cmd/platform

run: build ## Run the server with development defaults
	PLATFORM_ENV=development PLATFORM_FIXTURE_PROVIDER_ENABLED=true \
	PLATFORM_BOOTSTRAP_OWNER_USER=$${OWNER_USER:-owner} \
	PLATFORM_BOOTSTRAP_OWNER_PASSWORD=$${OWNER_PASS:-owner-password-123} \
	$(BIN) serve

migrate: build ## Apply migrations
	$(BIN) migrate

seed: build ## Load the synthetic demo catalog (development/test only)
	$(BIN) seed-fixture

test: ## Go unit + integration tests
	go test ./...

test-race: ## Go tests with the race detector
	go test -race -timeout 300s ./...

vet: ## go vet
	go vet ./...

fmt: ## gofmt the module
	gofmt -l -w .

web-install: ## Install web dependencies from the lockfile
	cd $(WEB) && npm ci

web-build: ## Build the SPA into web/dist
	cd $(WEB) && npm run build

web-typecheck: ## TypeScript typecheck
	cd $(WEB) && npm run typecheck

web-test: ## Vitest component tests
	cd $(WEB) && npm run test -- --run

e2e: build web-build ## Playwright end-to-end tests against a throwaway instance
	@# The suite creates real requests, grants and library files. It must never touch the
	@# operator's database: a run would consume the per-user quota, fill the active-request
	@# cap and leave test rows in the history. This target starts its own server on a
	@# temporary database, a free port and a temp staging/library root, then removes it.
	@set -e; \
	RUN=$$(mktemp -d "$${TMPDIR:-/tmp}/amdl-e2e.XXXXXX"); \
	PORT=$$(python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1]);s.close()'); \
	echo "e2e: isolated instance on 127.0.0.1:$$PORT (data: $$RUN)"; \
	head -c 32 /dev/urandom | base64 > "$$RUN/master.key"; \
	PLATFORM_ENV=development PLATFORM_LISTEN=127.0.0.1:$$PORT \
	PLATFORM_PUBLIC_URL=http://127.0.0.1:$$PORT \
	PLATFORM_DB_PATH="$$RUN/platform.db" PLATFORM_TMP_DIR="$$RUN/staging" \
	PLATFORM_LIBRARY_ENABLED=true PLATFORM_LIBRARY_ROOT="$$RUN/library" \
	PLATFORM_MASTER_KEY_FILE="$$RUN/master.key" \
	PLATFORM_FIXTURE_PROVIDER_ENABLED=true PLATFORM_DEFAULT_PRESET=download_only \
	PLATFORM_BOOTSTRAP_OWNER_USER=owner PLATFORM_BOOTSTRAP_OWNER_PASSWORD=owner-password-123 \
	PLATFORM_DEFAULT_USER_DAILY_LIMIT=500 \
	PLATFORM_WEB_DIR=$$(pwd)/$(WEB)/dist \
	$(BIN) > "$$RUN/server.log" 2>&1 & \
	SRV=$$!; \
	trap 'kill $$SRV 2>/dev/null || true; wait $$SRV 2>/dev/null || true; rm -rf "$$RUN"' EXIT INT TERM; \
	for i in $$(seq 1 60); do \
	  if curl -fsS "http://127.0.0.1:$$PORT/healthz" >/dev/null 2>&1; then break; fi; \
	  if ! kill -0 $$SRV 2>/dev/null; then echo "server exited early:"; cat "$$RUN/server.log"; exit 1; fi; \
	  sleep 0.5; \
	done; \
	curl -fsS "http://127.0.0.1:$$PORT/healthz" >/dev/null || { echo "server never became healthy:"; cat "$$RUN/server.log"; exit 1; }; \
	echo "e2e: seeding the isolated catalogue"; \
	PLATFORM_ENV=development PLATFORM_DB_PATH="$$RUN/platform.db" \
	$(BIN) seed-fixture >/dev/null || { echo "seed failed"; exit 1; }; \
	cd $(WEB) && BASE_URL="http://127.0.0.1:$$PORT" E2E_PASS=owner-password-123 npx playwright test

compose-config: ## Validate the Compose file
	docker compose -f deploy/compose.yml config --quiet

# The two key files are consumed by Docker as bind-mounted secrets, so a missing one
# fails deep inside the daemon with an unhelpful "source path does not exist". Check
# first and say what to run.
compose-secrets:
	@for f in platform_master_key platform_backup_key; do \
		if [ ! -s deploy/secrets/$$f ]; then \
			echo "missing deploy/secrets/$$f"; \
			echo "  head -c 32 /dev/urandom | base64 > deploy/secrets/$$f"; \
			echo "  chmod 600 deploy/secrets/$$f"; \
			exit 1; \
		fi; \
	done

compose-up: compose-secrets ## Start the full stack (platform + proxy)
	docker compose -f deploy/compose.yml up -d --build

compose-down: ## Stop the stack and delete its volumes
	docker compose -f deploy/compose.yml down -v

verify: vet test-race web-typecheck web-build compose-config ## Everything CI runs
