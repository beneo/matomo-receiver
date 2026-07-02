# syntax=docker/dockerfile:1

# Stage 1: Builder (固定 linux/amd64 架构)
FROM --platform=linux/amd64 golang:1.25 AS builder

# 版本号通过 --build-arg 传入
ARG VERSION=dev

WORKDIR /app

# Download dependencies
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Build the binary
# -ldflags: -s -w strips debug, -X injects version
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w -X main.Version=${VERSION}" -o matomo-receiver ./cmd/server

# Stage 2: Runtime (固定 linux/amd64 架构)
FROM --platform=linux/amd64 alpine:latest

WORKDIR /app

# Install dependencies (CA certs for HTTPS, tzdata for timezones)
RUN apk add --no-cache ca-certificates tzdata

# Copy binary from builder
COPY --from=builder /app/matomo-receiver .

# Copy assets
COPY --from=builder /app/assets/matomo.js ./matomo.js
COPY --from=builder /app/assets/GeoIP2-City.mmdb ./GeoIP2-City.mmdb

# Environment variables with safe defaults (Secrets should be passed at runtime)
ENV TZ=Asia/Shanghai \
    BIND_ADDR=:8080 \
    LOG_LEVEL=info \
    MATOMO_JS_PATH=./matomo.js \
    METRICS_PATH=/metrics \
    # Feature Flags
    ENABLE_VISIT_MANAGER=true \
    ENABLE_ACTION_MANAGER=true \
    ENABLE_GOALS=false \
    ENABLE_EXCLUSIONS=true \
    ENABLE_AUTH=true \
    # Data Enrichment
    ENABLE_DEVICE_DETECTOR=true \
    ENABLE_GEOIP=true \
    GEOIP_DB_PATH=./GeoIP2-City.mmdb \
    ENABLE_REFERRER_PARSER=true \
    # Security Defaults
    REQUIRE_AUTH_FOR_IP=true \
    REQUIRE_AUTH_FOR_TIME=true

# Expose HTTP port
EXPOSE 8080

# Healthcheck
HEALTHCHECK --interval=30s --timeout=3s \
  CMD wget -q --spider http://localhost:8080/health || exit 1

# Run the application
CMD ["./matomo-receiver"]