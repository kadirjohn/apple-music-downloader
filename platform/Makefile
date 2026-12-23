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

e2e: ## Playwright end-to-end tests (needs a running server with a fresh DB)
	@echo "note: the suite creates real requests against the real database. The default"
	@echo "daily quota is 20 per user, so run it on a clean DB or the run will hit 429."
	cd $(WEB) && npx playwright test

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
