# syntax=docker/dockerfile:1.7

FROM --platform=linux/amd64 golang:1.25.4-alpine3.22@sha256:d3f0cf7723f3429e3f9ed846243970b20a2de7bae6a5b66fc5914e228d831bbb AS builder

ARG VERSION

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal
COPY assets ./assets

RUN gzip -c assets/matomo.js > assets/matomo.js.hertz.gz && \
    touch -r assets/matomo.js assets/matomo.js.hertz.gz && \
    gzip -t assets/matomo.js.hertz.gz

RUN test -n "${VERSION}" && \
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w -X main.Version=${VERSION}" \
    -o /out/matomo-receiver ./cmd/server

FROM --platform=linux/amd64 alpine:3.22.1@sha256:4bcff63911fcb4448bd4fdacec207030997caf25e9bea4045fa6c8c44de311d1

ARG VERSION

RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S receiver && \
    adduser -S -G receiver receiver

WORKDIR /app

COPY --from=builder --chown=receiver:receiver /out/matomo-receiver ./matomo-receiver
COPY --from=builder --chown=receiver:receiver /src/assets/matomo.js ./matomo.js
COPY --from=builder --chown=receiver:receiver /src/assets/matomo.js.hertz.gz ./matomo.js.hertz.gz
COPY --from=builder --chown=receiver:receiver /src/assets/GeoIP2-City.mmdb ./GeoIP2-City.mmdb

ENV TZ=Asia/Shanghai \
    BIND_ADDR=:8080 \
    LOG_LEVEL=info \
    MATOMO_JS_PATH=/app/matomo.js \
    GEOIP_DB_PATH=/app/GeoIP2-City.mmdb \
    METRICS_PATH=/metrics \
    STARROCKS_WRITE_MODE=stream_load

LABEL org.opencontainers.image.revision="${VERSION}"

USER receiver

EXPOSE 8080
STOPSIGNAL SIGTERM

HEALTHCHECK --interval=15s --timeout=3s --start-period=30s --retries=4 \
  CMD wget -q --spider http://127.0.0.1:8080/ready || exit 1

ENTRYPOINT ["/app/matomo-receiver"]
