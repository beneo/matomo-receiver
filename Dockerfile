# syntax=docker/dockerfile:1

# Stage 1: Builder
FROM golang:1.25 AS builder

WORKDIR /app

# Download dependencies
COPY go.mod go.sum ./ 
RUN go mod download

# Copy source code
COPY . .

# Build the binary
# -ldflags="-s -w" strips debug information for smaller binary size
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o matomo-receiver ./cmd/server

# Stage 2: Runtime
# Use Alpine for small size and availability of basic tools (wget) for healthcheck
FROM alpine:latest

WORKDIR /app

# Install dependencies (CA certs for HTTPS, tzdata for timezones)
RUN apk add --no-cache ca-certificates tzdata

# Copy binary from builder
COPY --from=builder /app/matomo-receiver .

# Copy matomo.js asset
# Ensure this file exists in your build context (.tmp/matomo/matomo.js)
# If not, you may need to mount it or download it during build
COPY --from=builder /app/.tmp/matomo/matomo.js ./matomo.js

# Environment variables with safe defaults (Secrets should be passed at runtime)
ENV BIND_ADDR=:8080 \
    LOG_LEVEL=info \
    MATOMO_JS_PATH=./matomo.js \
    METRICS_PATH=/metrics \
    # Feature Flags
    ENABLE_VISIT_MANAGER=true \
    ENABLE_ACTION_MANAGER=true \
    ENABLE_GOALS=false \
    ENABLE_EXCLUSIONS=true \
    ENABLE_AUTH=true \
    # Security Defaults
    REQUIRE_AUTH_FOR_IP=true \
    REQUIRE_AUTH_FOR_TIME=true

# Expose HTTP port
EXPOSE 8080

# Healthcheck
HEALTHCHECK --interval=30s --timeout=3s \
  CMD wget -q --spider http://localhost:8080/healthz || exit 1

# Run the application
CMD ["./matomo-receiver"]