APP_NAME := lapwing
DESKTOP_APP := lapwing-desktop
BIN_DIR  := bin
BINARY   := $(BIN_DIR)/$(APP_NAME)
DESKTOP_BINARY := $(BIN_DIR)/$(DESKTOP_APP)
SRC      := ./cmd/server
DESKTOP_SRC := ./cmd/desktop

VERSION    ?= $(shell bash scripts/version.sh version)
COMMIT     ?= $(shell bash scripts/version.sh commit)
BUILD_TIME ?= $(shell bash scripts/version.sh build-time)
RELEASE_REPO ?= $(shell bash scripts/version.sh release-repo)
TELEMETRY_ENDPOINT ?= $(shell bash scripts/version.sh telemetry-endpoint)
LDFLAGS    := -s -w -X github.com/open-free-llm-api/lapwing/internal/server.Version=$(VERSION) -X github.com/open-free-llm-api/lapwing/internal/server.Commit=$(COMMIT) -X github.com/open-free-llm-api/lapwing/internal/server.BuildTime=$(BUILD_TIME) -X github.com/open-free-llm-api/lapwing/internal/server.ReleaseRepo=$(RELEASE_REPO)
ifneq ($(strip $(TELEMETRY_ENDPOINT)),)
LDFLAGS    += -X github.com/open-free-llm-api/lapwing/internal/telemetry.DefaultEndpoint=$(TELEMETRY_ENDPOINT)
endif

.PHONY: all build build-frontend dev-frontend dev preview run desktop run-desktop test clean release-all version bump help

all: build

help:
	@echo "Lapwing build targets:"
	@echo "  make desktop        - Build native desktop app (with embedded frontend) into $(BIN_DIR)/"
	@echo "  make run-desktop    - Build and run native desktop app (window + system tray)"
	@echo "  make dev            - Start backend server and run Vite dev server (localhost:5173)"
	@echo "  make preview        - Build frontend and run single-binary preview (localhost:8399)"
	@echo "  make build          - Build single-binary CLI server into $(BIN_DIR)/"
	@echo "  make run            - Build and run CLI gateway server"
	@echo "  make release-all    - Build multi-platform binaries (Darwin arm64/amd64, Linux amd64, Windows)"
	@echo "  make test           - Run automated test suite"
	@echo "  make version        - Print resolved build version metadata"
	@echo "  make bump V=0.2.0   - Sync VERSION and web/package.json to a new SemVer"
	@echo "  make clean          - Remove build artifacts"

dev:
	@echo "[dev] Checking/starting backend server..."
	@pgrep -x "$(APP_NAME)" >/dev/null || (go build -o $(BINARY) $(SRC) && GATEWAY_ENV=development ./$(BINARY) &)
	@echo "[dev] Starting Vite dev server (proxying to :8399)..."
	cd web && npm run dev

dev-frontend:
	@echo "[dev] Starting Vite dev server..."
	cd web && npm run dev

build-frontend:
	@echo "Building frontend assets to web/dist..."
	cd web && npm run build

build: build-frontend
	@mkdir -p $(BIN_DIR)
	@rm -f $(BINARY)
	@echo "Building $(APP_NAME) (v$(VERSION)) to $(BINARY)..."
	go build -ldflags="$(LDFLAGS)" -o $(BINARY) $(SRC)
	@echo "Build complete: $(BINARY)"

desktop: build-frontend
	@mkdir -p $(BIN_DIR)
	@rm -f $(DESKTOP_BINARY)
	@echo "Building native desktop app (v$(VERSION)) to $(DESKTOP_BINARY)..."
	go build -ldflags="$(LDFLAGS)" -o $(DESKTOP_BINARY) $(DESKTOP_SRC)
	@echo "Desktop build complete: $(DESKTOP_BINARY)"

run-desktop: desktop
	@echo "Starting native desktop app..."
	GATEWAY_ENV=development ./$(DESKTOP_BINARY)

preview: build
	@echo "[preview] Starting single-binary server (http://127.0.0.1:8399)..."
	GATEWAY_ENV=development ./$(BINARY)

release-all: build-frontend
	@mkdir -p $(BIN_DIR)
	@echo "Building release binaries (v$(VERSION)) to $(BIN_DIR)..."
	GOOS=darwin GOARCH=arm64 go build -ldflags="$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-darwin-arm64 $(SRC)
	GOOS=darwin GOARCH=amd64 go build -ldflags="$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-darwin-amd64 $(SRC)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-linux-amd64 $(SRC)
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="$(LDFLAGS)" -o $(BIN_DIR)/$(APP_NAME)-windows-amd64.exe $(SRC)
	@echo "Release build complete:"
	@ls -la $(BIN_DIR)

run: build
	@echo "Starting $(BINARY) (development mode)..."
	GATEWAY_ENV=development ./$(BINARY)

test:
	@echo "Running test suite..."
	go test -timeout=120s -v -count=1 ./...

clean:
	@echo "Cleaning build artifacts..."
	rm -rf $(BIN_DIR)
	rm -f $(APP_NAME) $(DESKTOP_APP)
	@echo "Clean complete"

version:
	@echo "version=$(VERSION) commit=$(COMMIT) build_time=$(BUILD_TIME) repo=$(RELEASE_REPO)"

bump:
	@bash scripts/bump-version.sh "$(V)"

