APP ?= matomo-receiver
BIN := bin/$(APP)

# Load .env file if exists
ifneq (,$(wildcard ./.env))
	include .env
	export
endif

.PHONY: build run dev test cover clean docker

# Build binary
build:
	go build -ldflags="-s -w" -o $(BIN) ./cmd/server

# Run with .env (production-like)
run: build
	./$(BIN)

# Development mode with common defaults
dev:
	BIND_ADDR=:8080 \
	LOG_LEVEL=debug \
	ENABLE_GEOIP=true \
	GEOIP_DB_PATH=./data/GeoLite2-City.mmdb \
	go run ./cmd/server

# Run tests
test:
	go test ./... -count=1

# Run tests with coverage
cover:
	go test ./... -coverprofile=coverage.out
	go tool cover -html=coverage.out -o coverage.html

# Clean build artifacts
clean:
	rm -rf bin/ coverage.out coverage.html

# Build Docker image
docker:
	docker build -t $(APP):latest .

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
	@echo "  make docker   - Build Docker image"
	@echo "  make geoip    - Download GeoIP database"
	@echo "  make clean    - Clean build artifacts"
