.PHONY: swagger license license-check third-party-licenses third-party-licenses-check format build-embedded build-test cross-build code-check ai-guidance-check build-backend build-frontend build-edge test-edge test-security build-compute test-compute package-compute build-flared test-tunnel build-dns test-dns check-rust-locks test-components build-all

VERSION ?= dev
BUILD_DATE ?= $(shell date -u +'%Y-%m-%dT%H:%M:%SZ')
MODULE = $(shell go list -m)

swagger:
	tools/codegen/swagger.sh
	go run ./tools/codegen/generate-automation-catalog
	go run ./tools/codegen/generate-api-clients

license:
	tools/lint/update_go_license.sh

license-check:
	tools/lint/update_go_license.sh --check

# 重新生成 THIRD_PARTY_LICENSES.md（需要本地 go / cargo / pnpm 依赖缓存）
third-party-licenses:
	node tools/license/gen-third-party-licenses.mjs

third-party-licenses-check:
	node tools/license/gen-third-party-licenses.mjs --check

format:
	@echo "==> Formatting backend Go source and removing unused imports..."
	@command -v goimports >/dev/null 2>&1 || { \
		echo "goimports not found, installing..."; \
		go install golang.org/x/tools/cmd/goimports@latest; \
	}
	goimports -w $$(find . -type f -name '*.go' -not -path './.git/*' -not -path './frontend/*' -not -path './ref/*' -not -path './components/shared/security/vendor/*')
	@echo "==> Formatting frontend source and removing unused imports..."
	cd frontend && pnpm format

build-embedded:
	@echo "==> Building embedded frontend version=$(VERSION) build_date=$(BUILD_DATE)..."
	cd frontend && \
		NEXT_PUBLIC_APP_VERSION="$(VERSION)" \
		NEXT_PUBLIC_APP_BUILD_DATE="$(BUILD_DATE)" \
		pnpm build:embed
	rm -rf internal/router/root/dist
	cp -R frontend/out internal/router/root/dist
	go build \
		-tags embed_frontend,sqlite_modernc \
		-ldflags "-s -w -X '$(MODULE)/internal/platform/buildinfo.Version=$(VERSION)' -X '$(MODULE)/internal/platform/buildinfo.BuildTime=$(BUILD_DATE)'" \
		-o bin/openflare-server \
		cmd/server/main.go

ai-guidance-check:
	@echo "==> Auditing AI-facing guidance and executable policy..."
	python3 tools/lint/check_ai_guidance.py --json .codex-artifacts/ai-guidance.json
	python3 -m unittest tools/lint/test_check_ai_guidance.py

code-check: ai-guidance-check
	@echo "==> Architecture guards..."
	@command -v rg >/dev/null 2>&1 || { echo 'error: rg (ripgrep) is required for architecture guards' >&2; exit 1; }
	@if [ -d internal/model ] && rg -n 'db\.DB\(|db\.Redis' internal/model --glob '*.go' -g '!*_test.go' ; then \
		echo 'error: internal/model must not access db.DB or db.Redis (non-test code)' >&2; \
		exit 1; \
	fi
	go test -count=1 ./internal/controlplane -run TestArchitecture
	go test -count=1 ./internal/repository/logstore -run TestAppsMustNotImportLogBackendDirectly
	node tools/codegen/generate-attack-rule-ids.mjs --check
	go run ./tools/codegen/generate-automation-catalog -check
	go run ./tools/codegen/generate-api-clients -check
	golangci-lint run
	cd frontend && node scripts/generate-pow-assets.mjs --check && node scripts/merge-i18n-fragments.mjs && pnpm check:i18n && pnpm tsc --noEmit --jsx preserve && npx eslint . --max-warnings 0

build-backend:
	@echo "==> Building backend version=$(VERSION) build_date=$(BUILD_DATE)..."
	go build -tags sqlite_modernc \
		-ldflags "-s -w -X '$(MODULE)/internal/platform/buildinfo.Version=$(VERSION)' -X '$(MODULE)/internal/platform/buildinfo.BuildTime=$(BUILD_DATE)'" \
		-o bin/openflare-server \
		cmd/server/main.go

build-edge:
	cargo build --manifest-path components/edge/Cargo.toml --release --locked
	install -D -m 0755 "$${CARGO_TARGET_DIR:-components/edge/target}/release/openflare-edge" bin/openflare-edge

test-security:
	cargo test --manifest-path components/shared/security/Cargo.toml --no-default-features
	cargo test --manifest-path components/shared/security/Cargo.toml

test-edge:
	cargo test --manifest-path components/edge/Cargo.toml --locked

build-compute:
	OPENFLARE_COMPUTE_VERSION="$(patsubst compute-v%,%,$(VERSION))" CARGO_PROFILE_RELEASE_STRIP=symbols \
		cargo build --manifest-path components/compute/Cargo.toml --release --locked
	install -D -m 0755 "$${CARGO_TARGET_DIR:-components/compute/target}/release/openflare-compute" bin/openflare-compute

test-compute:
	cargo test --manifest-path components/compute/Cargo.toml --locked

package-compute: build-compute
	bash tools/packaging/package-openflare-compute.sh "$(VERSION)"

build-flared:
	@echo "==> Building flared version=$(VERSION)..."
	OPENFLARE_TUNNEL_VERSION="$(VERSION)" cargo build --manifest-path components/tunnel/Cargo.toml --release --locked -p openflared
	install -D -m 0755 "$${CARGO_TARGET_DIR:-components/tunnel/target}/release/openflared" bin/openflared

test-tunnel:
	cargo test --manifest-path components/tunnel/Cargo.toml --locked

build-dns:
	@echo "==> Building openflare-dns version=$(VERSION)..."
	OPENFLARE_DNS_VERSION="$(VERSION)" cargo build --manifest-path components/dns/Cargo.toml --release --locked
	install -D -m 0755 "$${CARGO_TARGET_DIR:-components/dns/target}/release/openflare-dns" bin/openflare-dns

test-dns:
	cargo test --manifest-path components/dns/Cargo.toml --locked

check-rust-locks:
	python3 tools/lint/check_rust_locks.py

test-components: check-rust-locks test-security test-edge test-compute test-tunnel test-dns

build-all: build-backend build-edge build-compute build-flared build-dns

build-frontend:
	@echo "==> Building frontend version=$(VERSION) build_date=$(BUILD_DATE)..."
	cd frontend && \
		NEXT_PUBLIC_APP_VERSION="$(VERSION)" \
		NEXT_PUBLIC_APP_BUILD_DATE="$(BUILD_DATE)" \
		pnpm build:embed

build-test:
	@echo "==> Running frontend and backend build tests in parallel..."
	@PIDS=""; \
	STATUS=0; \
	( cd frontend && pnpm build:embed 2>&1 | sed 's/^/[frontend] /' ) & PIDS="$$PIDS $$!"; \
	( go test ./... && go build -o /dev/null ./... 2>&1 | sed 's/^/[backend]  /' ) & PIDS="$$PIDS $$!"; \
	for PID in $$PIDS; do \
		wait $$PID || STATUS=1; \
	done; \
	if [ $$STATUS -eq 0 ]; then \
		echo "==> All build tests passed."; \
	else \
		echo "==> Build test FAILED." >&2; \
		exit 1; \
	fi

cross-build:
	@echo "==> Cross-compiling \
	$(if $(GOOS),$(GOOS),linux/darwin/windows) × \
	$(if $(GOARCH),$(GOARCH),amd64/arm64) \
	(version=$(or $(VERSION),dev))..."
	@mkdir -p bin
	docker build \
		--file docker/Dockerfile.cross \
		--target export \
		--build-arg VERSION=$(or $(VERSION),dev) \
		--build-arg BUILD_DATE="$(shell date -u +'%Y-%m-%dT%H:%M:%SZ')" \
		$(if $(GOOS),--build-arg TARGET_OS=$(GOOS)) \
		$(if $(GOARCH),--build-arg TARGET_ARCH=$(GOARCH)) \
		--output type=local,dest=./bin \
		.
	@echo "==> Done. Binaries written to ./bin/"
	@ls -lh bin/

dev-f:
	@echo "==> Starting frontend development server..."
	cd frontend && pnpm dev

dev-b:
	@echo "==> Starting backend development server..."
	go run ./cmd/server all

dev:
	@echo "==> Starting frontend and backend development servers in parallel..."
	@PIDS=""; \
	STATUS=0; \
	( cd frontend && pnpm dev 2>&1 | sed 's/^/[frontend] /' ) & PIDS="$$PIDS $$!"; \
	( go run ./cmd/server all 2>&1 | sed 's/^/[backend]  /' ) & PIDS="$$PIDS $$!"; \
	for PID in $$PIDS; do \
		wait $$PID || STATUS=1; \
	done; \
	if [ $$STATUS -eq 0 ]; then \
		echo "==> All development servers exited successfully."; \
	else \
		echo "==> Development servers exited with errors." >&2; \
		exit 1; \
	fi


# Merge the current local branch into canary, push canary, then restore it.
# Dirty worktrees are auto-stashed and restored after the operation.
canary:
	@set -e; \
	if ! git rev-parse --git-dir >/dev/null 2>&1; then \
		echo "Error: not a git repository"; exit 1; \
	fi; \
	orig=$$(git rev-parse --abbrev-ref HEAD); \
	if [ "$$orig" = "HEAD" ]; then \
		echo "Error: detached HEAD; checkout a branch first"; exit 1; \
	fi; \
	if [ "$$orig" = "canary" ]; then \
		echo "Error: already on canary; checkout a source branch first"; exit 1; \
	fi; \
	stashed=0; \
	if [ -n "$$(git status --porcelain)" ]; then \
		echo "Working tree is dirty; stashing local changes..."; \
		git stash push -u -m "make canary auto-stash from $$orig"; \
		stashed=1; \
	fi; \
	cleanup() { \
		cur=$$(git rev-parse --abbrev-ref HEAD 2>/dev/null || true); \
		if [ "$$cur" != "$$orig" ]; then \
			echo "Restoring branch $$orig..."; \
			git checkout -q "$$orig"; \
		fi; \
		if [ "$$stashed" = "1" ]; then \
			echo "Restoring stashed local changes..."; \
			git stash pop; \
		fi; \
	}; \
	trap cleanup EXIT; \
	echo "Merging $$orig -> canary..."; \
	git checkout canary; \
	git merge --no-edit "$$orig"; \
	git push -u origin canary; \
	echo "Done: $$orig merged into canary and pushed."
