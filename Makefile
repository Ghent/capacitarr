.PHONY: lint format check build build\:frontend build\:backend down clean clean\:all help
.PHONY: ci lint\:ci test\:ci security\:ci cache\:clean api\:generate api\:check
.PHONY: lab\:up lab\:reset lab\:down lab\:logs lab\:scenarios lab\:record

# ─── Docker Cache Volumes ──────────────────────────────────────────────────────
# Named volumes persist Go/Node downloads across ephemeral 'docker run --rm'
# containers. First run downloads everything; subsequent runs use cache.
# Run 'make cache:clean' to remove all cached volumes.

GO_CACHE_VOLS  := -v capacitarr-gomod:/go/pkg/mod -v capacitarr-gobuild:/root/.cache/go-build
NODE_CACHE_VOLS := -v capacitarr-pnpm:/root/.local/share/pnpm/store

# ─── Code Quality (local tools, auto-fix mode) ────────────────────────────────

## Run ESLint (auto-fix) + golangci-lint (requires local install)
lint:
	@echo "→ Linting frontend (auto-fix)..."
	cd frontend && pnpm lint:fix
	@echo "→ Formatting backend (gofmt)..."
	gofmt -w backend/
	@echo "→ Linting backend (golangci-lint via Docker)..."
	@echo "→ Ensuring go:embed directory exists..."
	mkdir -p backend/frontend/dist && touch backend/frontend/dist/.gitkeep
	docker run --rm --pull missing -v $(CURDIR)/backend:/app $(GO_CACHE_VOLS) -w /app \
		golangci/golangci-lint:v2.11.4 sh -c "golangci-lint config verify && golangci-lint run ./..."
	@echo "✓ Lint complete"

## Run Prettier (auto-fix)
format:
	@echo "→ Formatting frontend..."
	cd frontend && pnpm format
	@echo "→ Formatting backend (gofmt)..."
	gofmt -w backend/
	@echo "✓ Format complete"

## Generate frontend API types from docs/reference/api/openapi.yaml
api\:generate:
	cd frontend && pnpm api:generate

## Fail if generated API types are stale or were hand-edited
api\:check:
	@echo "→ Checking generated API types..."
	cd frontend && pnpm api:generate
	@git diff --exit-code -- docs/reference/api/openapi.yaml frontend/app/types/generated/openapi.ts \
		|| (echo "✗ API types are stale. Run 'make api:generate' and commit the result." && exit 1)
	@echo "✓ Generated API types match OpenAPI"

## Verify code quality (no auto-fixes — CI-safe, matches CI pipeline exactly)
check: api\:check
	@echo "→ Checking frontend lint..."
	cd frontend && pnpm lint
	@echo "→ Checking frontend format..."
	cd frontend && pnpm format:check
	@echo "→ Checking frontend types..."
	cd frontend && pnpm typecheck
	@echo "→ Ensuring go:embed directory exists..."
	mkdir -p backend/frontend/dist && touch backend/frontend/dist/.gitkeep
	@echo "→ Checking backend (golangci-lint via Docker)..."
	docker run --rm --pull missing -v $(CURDIR)/backend:/app $(GO_CACHE_VOLS) -w /app \
		golangci/golangci-lint:v2.11.4 sh -c "golangci-lint config verify && golangci-lint run ./..."
	@echo "✓ All checks passed"

# ─── CI-Equivalent Checks (Docker-based, matches CI exactly) ──────────────────

## Lint all code (same Docker images + commands as CI pipeline)
lint\:ci:
	@echo "═══ CI Lint Stage ═══"
	@echo "→ [lint:go] golangci-lint (Docker: golangci/golangci-lint:v2.11.4)..."
	mkdir -p backend/frontend/dist && touch backend/frontend/dist/.gitkeep
	docker run --rm --pull missing -v $(CURDIR)/backend:/app $(GO_CACHE_VOLS) -w /app \
		golangci/golangci-lint:v2.11.4 sh -c "golangci-lint config verify && golangci-lint run ./..."
	@echo "→ [lint:frontend] API types + ESLint + Prettier (Docker: node:24-alpine)..."
	# Compares generated types before and after, so up-to-date but uncommitted types
	# pass. docs/ is mounted at /docs because the generator reads ../docs from /app.
	docker run --rm --pull missing -e CI=true -v $(CURDIR)/frontend:/app -v $(CURDIR)/docs:/docs:ro -v /app/node_modules $(NODE_CACHE_VOLS) -w /app \
		node:24-alpine sh -c "\
			npm install -g pnpm@10.32.1 --silent && \
			pnpm install --frozen-lockfile && \
			cp app/types/generated/openapi.ts /tmp/openapi.before.ts && \
			pnpm api:generate && \
			{ cmp -s /tmp/openapi.before.ts app/types/generated/openapi.ts || \
				{ echo '✗ API types were stale and have been regenerated. Review and commit them.'; exit 1; }; } && \
			pnpm lint && \
			pnpm format:check && \
			pnpm typecheck"
	@echo "✓ CI lint stage passed"

## Run all tests (same Docker images + commands as CI pipeline)
test\:ci:
	@echo "═══ CI Test Stage ═══"
	@echo "→ [test:go] go test (Docker: golang:1.26.12)..."
	mkdir -p backend/frontend/dist && touch backend/frontend/dist/.gitkeep
	docker run --rm --pull missing -v $(CURDIR)/backend:/app $(GO_CACHE_VOLS) -w /app \
		golang:1.26.12 sh -c "cd /app && go test -race -v ./... -count=1"
	@echo "→ [test:frontend] vitest (Docker: node:24-alpine)..."
	# A test compares the event types with the backend, which it reads from ../backend.
	docker run --rm --pull missing -e CI=true -v $(CURDIR)/frontend:/app -v $(CURDIR)/backend/internal/events:/backend/internal/events:ro -v /app/node_modules $(NODE_CACHE_VOLS) -w /app \
		node:24-alpine sh -c "\
			npm install -g pnpm@10.32.1 --silent && \
			pnpm install --frozen-lockfile && \
			pnpm test"
	@echo "✓ CI test stage passed"

## Run security scans (same Docker images + commands as CI pipeline)
security\:ci:
	@echo "═══ CI Security Stage ═══"
	@echo "→ [security:govulncheck] (Docker: golang:1.26.12-alpine)..."
	mkdir -p backend/frontend/dist && touch backend/frontend/dist/.gitkeep
	docker run --rm --pull missing -v $(CURDIR)/backend:/app $(GO_CACHE_VOLS) -w /app \
		golang:1.26.12-alpine sh -c "\
			go install golang.org/x/vuln/cmd/govulncheck@latest && \
			cd /app && govulncheck ./..."
	@echo "→ [security:pnpm-audit] (Docker: node:24-alpine)..."
	# --ignore-registry-errors: npm retired legacy audit endpoints (410 Gone)
	# pnpm <=10.x still uses the old endpoints. Trivy provides equivalent CVE coverage.
	# Remove flag when pnpm ships bulk advisory endpoint support (pnpm/pnpm#11265).
	docker run --rm --pull missing -e CI=true -v $(CURDIR)/frontend:/app -v /app/node_modules $(NODE_CACHE_VOLS) -w /app \
		node:24-alpine sh -c "\
			npm install -g pnpm@10.32.1 --silent && \
			pnpm install --frozen-lockfile && \
			pnpm audit --ignore-registry-errors"
	@echo "→ [security:trivy] Filesystem vulnerability scan (Docker: ghcr.io/aquasecurity/trivy:0.69.3)..."
	docker run --rm --pull missing -v $(CURDIR)/backend:/src ghcr.io/aquasecurity/trivy:0.69.3 \
		fs --exit-code 1 --severity HIGH,CRITICAL --scanners vuln /src
	docker run --rm --pull missing -v $(CURDIR)/frontend:/src ghcr.io/aquasecurity/trivy:0.69.3 \
		fs --exit-code 1 --severity HIGH,CRITICAL --scanners vuln /src
	@echo "→ [security:gitleaks] Secret scanning (Docker: zricethezav/gitleaks:v8.30.1)..."
	docker run --rm --pull missing -v $(CURDIR):/src zricethezav/gitleaks:v8.30.1 \
		detect --source /src --config /src/.gitleaks.toml --verbose
	@echo "→ [security:semgrep] SAST scan (Docker: semgrep/semgrep:1.155.0)..."
	docker run --rm --pull missing -v $(CURDIR):/src semgrep/semgrep:1.155.0 \
		semgrep scan --config=auto --error /src
	@echo "✓ CI security stage passed"

## Run a logged-in OWASP ZAP scan of every API operation against a throwaway build
## of this checkout. Never touches a running instance or its data. Exits non-zero
## on any ZAP warning, server error, or endpoint the scan missed. Reports: zap-out/
security\:zap:
	./scripts/zap/run.sh

## Scan the built Docker image for OS-level and binary CVEs (requires prior `make build`)
security\:image:
	@echo "═══ Container Image Scan ═══"
	@echo "→ [security:trivy-image] Scanning Docker image (Docker: ghcr.io/aquasecurity/trivy:0.69.3)..."
	docker run --rm --pull missing -v /var/run/docker.sock:/var/run/docker.sock \
		ghcr.io/aquasecurity/trivy:0.69.3 image --exit-code 1 --severity HIGH,CRITICAL --scanners vuln \
		capacitarr-capacitarr:latest
	@echo "✓ Container image scan passed"

## Run the full CI pipeline locally (lint + test + security)
ci: lint\:ci test\:ci security\:ci
	@echo ""
	@echo "════════════════════════════════════════"
	@echo "  ✓ Full CI pipeline passed locally"
	@echo "════════════════════════════════════════"

# ─── Standalone Builds ────────────────────────────────────────────────────────

## Build the frontend SPA (output: frontend/.output/public)
build\:frontend:
	@echo "→ Building frontend..."
	cd frontend && pnpm install --frozen-lockfile && pnpm run build
	@echo "✓ Frontend built → frontend/.output/public"

## Build the backend binary with embedded frontend (output: backend/capacitarr)
build\:backend: build\:frontend
	@echo "→ Copying frontend assets into backend..."
	mkdir -p backend/frontend/dist
	cp -r frontend/.output/public/* backend/frontend/dist/
	@echo "→ Building backend..."
	cd backend && CGO_ENABLED=0 go build \
		-ldflags="-w -s \
		-X main.version=$$(git describe --tags --always) \
		-X main.commit=$$(git rev-parse --short HEAD) \
		-X main.buildDate=$$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
		-o capacitarr main.go
	@echo "✓ Backend built → backend/capacitarr"

# ─── Docker ───────────────────────────────────────────────────────────────────

## Build and start via Docker Compose (no-cache, real build args)
build:
	APP_VERSION=$$(git describe --tags --always 2>/dev/null || echo "dev-local") \
	COMMIT_SHA=$$(git rev-parse --short HEAD 2>/dev/null || echo "unknown") \
	BUILD_DATE=$$(date -u +%Y-%m-%dT%H:%M:%SZ) \
	docker compose build --no-cache
	docker compose up -d

## Stop and remove containers
down:
	docker compose down

## Safe clean: remove containers and build cache (preserves volumes)
clean:
	docker compose down
	docker builder prune -f

## Full clean: remove containers, volumes, and build cache (DESTROYS DATA)
clean\:all:
	docker compose down -v
	docker builder prune -f

## Remove CI cache volumes (Go modules, Go build cache, pnpm store)
cache\:clean:
	@echo "→ Removing CI cache volumes..."
	-docker volume rm capacitarr-gomod capacitarr-gobuild capacitarr-pnpm 2>/dev/null
	@echo "✓ CI cache volumes removed"

# ─── Test Lab ─────────────────────────────────────────────────────────────────
# A throwaway Capacitarr with live deletions against fake media services. It never
# touches a running instance or its data. See docs/development.md.
# Options: SCENARIO=shared-disk MODE=approval LAB_PORT=2188

export SCENARIO MODE LAB_PORT APP

## Build this checkout and start it in the test lab
lab\:up:
	./scripts/testlab/run.sh up

## Start over without rebuilding
lab\:reset:
	./scripts/testlab/run.sh reset

## Stop and remove the test lab
lab\:down:
	./scripts/testlab/run.sh down

## Follow what Capacitarr deletes in the test lab
lab\:logs:
	./scripts/testlab/run.sh logs

## List the test lab's scenarios
lab\:scenarios:
	./scripts/testlab/run.sh scenarios

## Save which fields a real app sends, such as APP=radarr. Sends only GET requests.
## Needs RECORD_URL and RECORD_KEY in the environment
lab\:record:
	@./scripts/testlab/run.sh record

# ─── Help ─────────────────────────────────────────────────────────────────────

## Show available targets
help:
	@echo "Capacitarr Development Commands"
	@echo "================================"
	@echo ""
	@echo "CI Pipeline (Docker-based — matches GitHub Actions exactly):"
	@echo "  make ci             - Run full CI pipeline locally (lint + test + security)"
	@echo "  make lint:ci        - Lint all code (golangci-lint + ESLint + Prettier + typecheck)"
	@echo "  make test:ci        - Run all tests (go test + vitest)"
	@echo "  make security:ci    - Run security scans (govulncheck + pnpm audit + trivy + gitleaks + semgrep)"
	@echo "  make security:image - Scan Docker image for CVEs (requires prior make build)"
	@echo "  make security:zap   - Run OWASP ZAP API scan (builds its own throwaway instance)"
	@echo ""
	@echo "Code Quality (local, auto-fix mode):"
	@echo "  make lint           - Auto-fix lint issues (ESLint --fix + golangci-lint)"
	@echo "  make format         - Auto-format code (Prettier + gofmt)"
	@echo "  make check          - Verify code quality (no auto-fixes)"
	@echo "  make api:generate   - Generate frontend types from openapi.yaml"
	@echo "  make api:check      - Fail if generated API types drifted"
	@echo ""
	@echo "Standalone Builds:"
	@echo "  make build:frontend - Build frontend SPA"
	@echo "  make build:backend  - Build backend binary with embedded frontend"
	@echo ""
	@echo "Docker:"
	@echo "  make build          - Build and start via Docker Compose (no-cache, real build args)"
	@echo "  make down           - Stop containers"
	@echo "  make clean          - Remove containers and build cache (safe)"
	@echo "  make clean:all      - Remove containers, volumes, and build cache (DESTROYS DATA)"
	@echo "  make cache:clean    - Remove CI cache volumes (Go modules, pnpm store)"
	@echo ""
	@echo "Test Lab (live deletions against fake media services):"
	@echo "  make lab:up         - Build and start (SCENARIO=shared-disk MODE=approval LAB_PORT=2188)"
	@echo "  make lab:reset      - Start over without rebuilding"
	@echo "  make lab:logs       - Follow what Capacitarr deletes"
	@echo "  make lab:scenarios  - List the scenarios"
	@echo "  make lab:down       - Stop and remove it"
	@echo "  make lab:record     - Save which fields a real app sends (APP=radarr, see docs/development.md)"
	@echo ""
	@echo "Workflow: make lint format → make ci → commit → push"
