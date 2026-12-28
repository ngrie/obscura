GO           ?= go
GOLANGCI     ?= golangci-lint
GOVULNCHECK  ?= govulncheck
FUZZTIME     ?= 30s
FRONTEND_DIR := frontend
HAS_FRONTEND := $(wildcard $(FRONTEND_DIR)/package.json)

BIN          := bin/obscura
IMAGE        ?= obscura:latest
# Local directories for development (gitignored).
DEV_ENV      := OBSCURA_DATA_DIR=./data OBSCURA_WORK_DIR=./work OBSCURA_LISTEN_ADDR=localhost:8080

.PHONY: build frontend run dev lint test test-integration fuzz vuln cover check docker docker-smoke

## build: frontend (if present) embedded into a static binary
build: frontend
	CGO_ENABLED=0 $(GO) build -trimpath -o $(BIN) ./cmd/obscura

frontend:
ifneq ($(HAS_FRONTEND),)
	cd $(FRONTEND_DIR) && npm ci && npm run build
endif

## run: build and serve everything on http://localhost:8080
run: build
	$(DEV_ENV) OBSCURA_ORIGIN=http://localhost:8080 ./$(BIN)

## dev: backend on :8080 for the Vite dev server on :5173 (which proxies /api)
dev:
ifneq ($(HAS_FRONTEND),)
	@trap 'kill 0' INT TERM EXIT; \
	$(DEV_ENV) OBSCURA_ORIGIN=http://localhost:5173 $(GO) run ./cmd/obscura & \
	cd $(FRONTEND_DIR) && npm run dev
else
	$(DEV_ENV) OBSCURA_ORIGIN=http://localhost:5173 $(GO) run ./cmd/obscura
endif

lint:
	$(GOLANGCI) run ./...
ifneq ($(HAS_FRONTEND),)
	cd $(FRONTEND_DIR) && npm run lint
endif

## test: fast tests, skips ffmpeg integration tests
test:
	$(GO) test -race -short ./...
ifneq ($(HAS_FRONTEND),)
	cd $(FRONTEND_DIR) && npm test
endif

test-integration:
	$(GO) test -race ./...
ifneq ($(HAS_FRONTEND),)
	cd $(FRONTEND_DIR) && npm test
endif

## fuzz: runs every fuzz target in turn (go test fuzzes only one target per invocation)
fuzz:
	@set -e; for pkg in $$($(GO) list ./...); do \
		for target in $$($(GO) test -list '^Fuzz' $$pkg | grep '^Fuzz' || true); do \
			echo "==> $$pkg $$target ($(FUZZTIME))"; \
			$(GO) test -run '^$$' -fuzz "^$$target\$$" -fuzztime $(FUZZTIME) $$pkg; \
		done; \
	done

vuln:
	$(GOVULNCHECK) ./...
ifneq ($(HAS_FRONTEND),)
	cd $(FRONTEND_DIR) && npm audit --omit=dev
endif

cover:
	$(GO) test -race -coverprofile=coverage.out -covermode=atomic ./...
	$(GO) tool cover -func=coverage.out | tail -n 1

## check: must pass before every merge
check: lint test-integration vuln

docker:
	docker build $(DOCKER_BUILD_FLAGS) -t $(IMAGE) .

## docker-smoke: setup, upload, Range request and lock against the hardened image
docker-smoke: docker
	scripts/docker-smoke.sh $(IMAGE)
