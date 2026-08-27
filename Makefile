APP ?= matomo-receiver
BIN := bin/$(APP)
GO ?= go
GO_TOOLCHAIN ?= go1.25.4
GIT_SHA := $(shell git rev-parse --verify HEAD)

# Load .env file if exists
ifneq (,$(wildcard ./.env))
	include .env
	export
endif

.PHONY: build run dev test cover clean docker

# Build binary
build:
	GOTOOLCHAIN=$(GO_TOOLCHAIN) $(GO) build -trimpath \
		-ldflags="-s -w -X main.Version=$(GIT_SHA)" \
		-o $(BIN) ./cmd/server

# Run with .env (production-like)
run: build
	./$(BIN)

# Development mode with common defaults
dev:
	BIND_ADDR=:8080 \
	LOG_LEVEL=debug \
	ENABLE_GEOIP=true \
	GEOIP_DB_PATH=./data/GeoLite2-City.mmdb \
	GOTOOLCHAIN=$(GO_TOOLCHAIN) $(GO) run ./cmd/server

# Run tests
test:
	GOTOOLCHAIN=$(GO_TOOLCHAIN) $(GO) test ./... -count=1

# Run tests with coverage
cover:
	GOTOOLCHAIN=$(GO_TOOLCHAIN) $(GO) test ./... -coverprofile=coverage.out
	GOTOOLCHAIN=$(GO_TOOLCHAIN) $(GO) tool cover -html=coverage.out -o coverage.html

# Clean build artifacts
clean:
	rm -rf bin/ coverage.out coverage.html

# Build Docker image
docker:
	@test -z "$$(git status --porcelain)" || \
		( echo "refusing to build a SHA-labelled image from a dirty worktree" >&2; exit 1 )
	docker build --platform linux/amd64 \
		--build-arg VERSION=$(GIT_SHA) \
		-t $(APP):git-$(GIT_SHA) .

# Download GeoIP database
geoip:
	@mkdir -p data
	@echo "Downloading GeoLite2-City.mmdb..."
	wget -q -O data/GeoLite2-City.mmdb \
		https://github.com/P3TERX/GeoLite.mmdb/raw/download/GeoLite2-City.mmdb
	@echo "Done: data/GeoLite2-City.mmdb"

# Show help
help:
	@echo "Usage:"
	@echo "  make dev      - Run in dev mode (debug log, GeoIP enabled)"
	@echo "  make run      - Run with .env config"
	@echo "  make build    - Build binary"
	@echo "  make test     - Run tests"
	@echo "  make cover    - Run tests with coverage report"
	@echo "  make docker   - Build a local immutable-SHA Docker image (clean tree only)"
	@echo "  make geoip    - Download GeoIP database"
	@echo "  make clean    - Clean build artifacts"
