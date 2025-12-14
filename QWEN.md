# Matomo StarRocks Receiver - Project Context

## 🚀 Project Overview

**Matomo StarRocks Receiver** is a high-performance, drop-in replacement for the standard PHP Matomo Tracker (`matomo.php`) written in **Go**. It's designed to handle massive traffic loads by writing analytics data directly into **StarRocks** (a high-performance analytical database), bypassing the traditional MySQL bottleneck.

### Key Characteristics
- **Performance**: Built with Go (Hertz framework) and StarRocks, capable of handling tens of thousands of requests per second per node
- **API Compatibility**: Maintains 100% API compatibility with the standard Matomo JavaScript Tracker
- **Architecture**: Modular design with feature flags for flexible module activation
- **Observability**: Native integration with Prometheus (metrics) and OpenTelemetry (tracing)

## 🏗️ Architecture & Technology Stack

### Core Technologies
- **Go 1.25.4**: Primary development language
- **CloudWeGo Hertz**: High-performance web framework
- **StarRocks**: OLAP database for analytics data storage
- **Redis**: Session state management, action caching, and token authentication
- **Prometheus**: Metrics collection and monitoring
- **OpenTelemetry**: Distributed tracing

### Project Structure
```
matomo-receiver/
├── cmd/server/              # Application entry point
│   ├── main.go             # Server initialization and module wiring
│   └── main_test.go        # Integration tests
├── internal/               # Core business logic
│   ├── config/            # Configuration management
│   ├── handler/           # HTTP request handlers
│   ├── ingest/            # Data ingestion and batch processing
│   ├── tracker/           # Core tracking logic and modules
│   ├── starrocks/         # StarRocks database interactions
│   ├── cache/             # Redis-based caching layer
│   ├── middleware/        # HTTP middleware components
│   ├── model/             # Data models and structures
│   ├── obs/               # Observability (metrics, tracing)
│   └── assets/            # Static assets (matomo.js)
├── server/                # Legacy server files (non-directory)
├── docs/                  # Documentation
├── deploy/                # Deployment configurations
├── data/                  # GeoIP database and data files
└── logs/                  # Application logs
```

## 🛠️ Building and Running

### Prerequisites
- Go 1.25.4 or later
- Redis server
- StarRocks database with MySQL protocol enabled
- Optional: GeoIP database (MaxMind GeoLite2-City.mmdb)

### Development Commands

#### Using Make (Recommended)
```bash
# Development mode with debug logging and GeoIP enabled
make dev

# Build production binary
make build

# Run with .env configuration
make run

# Run tests
make test

# Generate test coverage report
make cover

# Build Docker image
make docker

# Download GeoIP database
make geoip

# Clean build artifacts
make clean
```

#### Manual Go Commands
```bash
# Install dependencies
go mod download

# Run in development mode
BIND_ADDR=:8080 LOG_LEVEL=debug ENABLE_GEOIP=true GEOIP_DB_PATH=./data/GeoLite2-City.mmdb go run ./cmd/server

# Build binary
go build -ldflags="-s -w" -o bin/matomo-receiver ./cmd/server

# Run tests
go test ./... -count=1
```

### Docker Deployment

#### Quick Start
```bash
# 1. Copy environment template
cp env.example .env

# 2. Edit .env with your configurations (STARROCKS_DSN, REDIS_ADDR)
vim .env

# 3. Start with Docker Compose
docker-compose up -d
```

#### Docker Commands
```bash
# Build image
docker build -t matomo-receiver:latest .

# Run container
docker run -d \
  -p 8080:8080 \
  -e STARROCKS_DSN="user:pass@tcp(starrocks-fe:9030)/matomo" \
  -e REDIS_ADDR="redis:6379" \
  -e ENABLE_VISIT_MANAGER=true \
  -e ENABLE_ACTION_MANAGER=true \
  matomo-receiver:latest
```

## ⚙️ Configuration

### Environment Variables

#### Core Settings (Required)
| Variable | Default | Description |
|----------|---------|-------------|
| `BIND_ADDR` | `:8080` | HTTP listen address |
| `STARROCKS_DSN` | - | **Required**. MySQL DSN (e.g., `root:@tcp(fe:9030)/matomo`) |
| `REDIS_ADDR` | `localhost:6379` | Redis connection address |

#### Feature Flags
| Variable | Default | Description |
|----------|---------|-------------|
| `ENABLE_VISIT_MANAGER` | `false` | Enable visitor session tracking |
| `ENABLE_ACTION_MANAGER` | `false` | Enable action deduplication & storage |
| `ENABLE_GOALS` | `false` | Enable goal/conversion tracking |
| `ENABLE_EXCLUSIONS` | `false` | Enable IP/UA exclusion rules |
| `ENABLE_AUTH` | `false` | Enable `token_auth` validation |

#### Performance Optimization
| Variable | Default | Description |
|----------|---------|-------------|
| `STARROCKS_WRITE_MODE` | `insert` | Write mode: `insert` or `stream_load` |
| `BATCH_SIZE` | `200` | Maximum events per batch |
| `BATCH_INTERVAL_MS` | `3000` | Flush interval in milliseconds |
| `ENABLE_PARALLEL_BATCHER` | `false` | Enable multi-worker processing |
| `ENABLE_REDIS_PIPELINE` | `true` | Enable Redis pipeline optimization |

### Configuration Profiles

#### High Throughput (>10K events/s)
```bash
STARROCKS_WRITE_MODE=stream_load
STREAM_LOAD_COMPRESSION=true
BATCH_SIZE=1000
BATCH_INTERVAL_MS=2000
ENABLE_PARALLEL_BATCHER=true
```

#### Low Latency (<1s)
```bash
STARROCKS_WRITE_MODE=stream_load
BATCH_SIZE=100
BATCH_INTERVAL_MS=500
```

#### Resource Constrained
```bash
STARROCKS_WRITE_MODE=insert
BATCH_SIZE=200
BATCH_INTERVAL_MS=3000
ENABLE_PARALLEL_BATCHER=false
```

## 🏢 Core Modules Architecture

The tracker implements 6 core modules based on the original PHP Matomo architecture:

| Module | Purpose | Feature Flag |
|--------|---------|--------------|
| **VisitManager** | Visitor session management (new/returning, visitor_count_visits) | `ENABLE_VISIT_MANAGER` |
| **ActionManager** | Action deduplication (merge same URL/Title, generate IDs) | `ENABLE_ACTION_MANAGER` |
| **Authenticator** | Token validation (verify token_auth) | `ENABLE_AUTH` |
| **ExclusionChecker** | Exclusion rules (IP blacklist, Bot detection) | `ENABLE_EXCLUSIONS` |
| **GoalManager** | Goal conversion tracking | `ENABLE_GOALS` |
| **SiteCache** | Site configuration caching | Shared by multiple modules |

All modules are no-op by default and activated through environment variables.

## 📊 Database Schema Differences

Compared to PHP Matomo (MySQL), this Go implementation optimizes for StarRocks OLAP scenarios:

| Field | PHP Matomo (MySQL) | Go Receiver (StarRocks) | Reason |
|-------|-------------------|-------------------------|---------|
| Visitor ID | `BINARY(8)` | `VARCHAR(16)` | Better readability and querying |
| Config ID | `BINARY(8)` | `VARCHAR(16)` | String format easier for debugging |
| IP Address | `VARBINARY(16)` | `VARCHAR(64)` | Human-readable, supports IPv4/IPv6 |

### Intentionally Omitted Fields
- Legacy/Plugin fields: `config_browser_engine`, `visitor_localtime`, etc.
- Calculated metrics: `visit_total_interactions`, detailed performance timings
- Latency fields: `visitor_seconds_since_*` (can be calculated at query time)

## 🔒 Security Features

### Built-in Protections
- **IP Validation**: Built-in IP/Time validation
- **Token Authentication**: Support for `token_auth` validation
- **Type Safety**: Strict type checking throughout the pipeline
- **Security Defaults**: 
  - `REQUIRE_AUTH_FOR_IP=true` (require admin auth for IP parameter)
  - `REQUIRE_AUTH_FOR_TIME=true` (require auth for backdating)

### Optional Security Features
- **IP Anonymization**: Configurable masking for IPv4/IPv6
- **Bot Detection**: User-Agent based exclusion rules
- **Rate Limiting**: Through batch processing and queue management

## 📈 Monitoring & Observability

### Metrics (Prometheus)
- Request counts and latencies
- Batch processing statistics
- Redis operation metrics
- StarRocks write performance
- Error rates and types

**Endpoint**: `/metrics` (configurable via `METRICS_PATH`)

### Tracing (OpenTelemetry)
- Request tracing through the entire pipeline
- Module-specific spans (VisitManager, ActionManager, etc.)
- Database operation tracing

**Configuration**: Set `OTEL_EXPORTER_ENDPOINT` (e.g., `localhost:4317` for Jaeger)

### Health Checks
- **Liveness**: `GET /healthz` - Basic service health
- **Readiness**: Integrated with Redis and StarRocks connectivity

## 🧪 Testing

### Test Structure
- **Unit Tests**: Individual module testing in respective packages
- **Integration Tests**: Full pipeline testing in `cmd/server/main_test.go`
- **Coverage**: Use `make cover` to generate HTML coverage reports

### Running Tests
```bash
# Run all tests
make test

# Run with coverage
make cover

# Run specific package
go test ./internal/tracker/...

# Run with verbose output
go test -v ./...
```

## 🚢 Deployment Considerations

### Horizontal Scaling
When deploying multiple instances, configure load balancer for visitor affinity:
```nginx
upstream matomo_receivers {
    hash $arg__id consistent;
    server instance1:8080;
    server instance2:8080;
}
```

This ensures same visitor events route to the same instance (avoiding Redis state conflicts).

### Production Checklist
- [ ] Set strong passwords for Redis and StarRocks
- [ ] Configure proper Redis persistence
- [ ] Set up monitoring and alerting
- [ ] Configure log rotation
- [ ] Set resource limits for containers
- [ ] Enable only required modules via feature flags
- [ ] Configure proper backup strategies for analytics data

### Resource Requirements
- **Memory**: 512MB - 2GB depending on batch size and concurrent connections
- **CPU**: 1-4 cores for typical workloads, scale with `BATCHER_WORKER_COUNT`
- **Network**: Low latency to Redis and StarRocks recommended

## 🔧 Development Conventions

### Code Style
- **Formatting**: `go fmt` (integrated in build process)
- **Linting**: Standard Go linting tools
- **Error Handling**: Consistent error wrapping and logging
- **Logging**: Structured logging with request IDs

### Module Design
- **Modularity**: Each tracker module is independently configurable
- **Interface-based**: Clear interfaces for testability and extensibility
- **Feature Flags**: New features behind environment variables (opt-in)

### Database Operations
- **Batch Processing**: All writes go through configurable batcher
- **Connection Management**: Proper connection pooling and lifecycle management
- **Error Handling**: Retry logic and circuit breaker patterns for StarRocks

### Caching Strategy
- **Redis Pipeline**: Enabled by default for 99.9% reduction in Redis calls
- **TTL Management**: Appropriate timeouts for different data types
- **Memory Efficiency**: Streaming operations to avoid memory bloat

## 📝 Development Guidelines

### Adding New Features
1. **Feature Flag**: Add environment variable for new functionality
2. **Module Pattern**: Follow existing module structure if adding tracker logic
3. **Configuration**: Add to `internal/config/config.go`
4. **Documentation**: Update this QWEN.md and README.md
5. **Tests**: Add unit and integration tests

### Performance Considerations
1. **Batch Operations**: Always batch database writes
2. **Redis Efficiency**: Use pipeline for multiple Redis operations
3. **Memory Management**: Avoid keeping large objects in memory
4. **Monitoring**: Add metrics for new performance-critical paths

### Debugging Tips
1. **Enable Debug Logging**: `LOG_LEVEL=debug` in development
2. **Request Tracing**: Use OpenTelemetry for request flow analysis
3. **Metrics Dashboard**: Monitor Prometheus metrics for performance bottlenecks
4. **Redis Inspection**: Use `redis-cli monitor` to trace Redis operations

## 🆘 Troubleshooting

### Common Issues

#### Connection Failures
```bash
# Check Redis connectivity
redis-cli -h $REDIS_ADDR ping

# Check StarRocks connectivity
mysql -h $(echo $STARROCKS_DSN | cut -d'@' -f2) -u $(echo $STARROCKS_DSN | cut -d':' -f1)
```

#### Performance Issues
- Monitor batch queue depth and adjust `BATCH_SIZE`/`BATCH_INTERVAL_MS`
- Check Redis memory usage and adjust TTL settings
- Consider enabling `stream_load` mode for higher throughput
- Monitor StarRocks load and adjust parallel settings

#### High Memory Usage
- Reduce `BATCH_SIZE` to lower memory footprint
- Check for memory leaks in custom modules
- Monitor goroutine count for potential leaks

### Logging
Logs are structured JSON format with request IDs for correlation:
```json
{
  "level": "info",
  "time": "2024-01-01T12:00:00Z",
  "msg": "GET /matomo.php status=200 duration=1.5ms rid=abc123"
}
```

## 📚 Additional Resources

- **README.md**: Project overview and usage examples
- **env.example**: Complete configuration reference
- **docs/**: Additional documentation (performance tuning, deployment guides)
- **Performance Benchmarks**: See `docs/performance.md` for detailed metrics

---

*This file serves as comprehensive context for future interactions with this Matomo StarRocks Receiver project. It should be updated as the project evolves.*