# Fibonacci HTTP Service

Go 1.27 HTTP service returning Fibonacci sequences, built with trusted-proxy
identity handling, role-gated limits, structured audit logs, Prometheus
metrics, and a single-binary `FROM scratch` container image.

## Design Notes

- Standard-library Go (`net/http` `ServeMux` routing, `log/slog`, `math/big`,
  `net/netip`, `uuid`); `prometheus/client_golang` is the only external runtime
  dependency.
- Fail-closed trusted-proxy auth: accepts `X-Forwarded-User` and
  `X-Forwarded-Groups` (configurable) only when the peer IP matches
  `--trusted-proxy-cidrs`. `--auth-disabled` is available as a CLI-only flag
  for local runs.
- Role-gated bounds:
  - Standard/anonymous callers: `n <= 30` (`--default-max-n`)
  - Callers with `--admin-role` (`admin`): `n <= 79` (`--admin-max-n`),
    keeping `F(78) = 8,944,394,323,791,464` exact in IEEE-754 `float64`.
  - Computed with `math/big.Int` and context cancellation checks so operators
    can raise limits in config without integer overflow.
- Dual-listener split: public API on `:8080`; internal `/metrics`, `/healthz`,
  and `/readyz` on `:9090`.
- Bounded metrics cardinality: static route labels and a capped (`100,000`)
  SHA-256 unique-user gauge (`fibonacci_unique_users_observed`) with no raw
  usernames in `/metrics`; full actor details go to JSON audit logs.

## Quick Start

### 1. Local Development (`--auth-disabled`)

```bash
make run-local
```

```bash
curl -s http://127.0.0.1:8080/api/v1/fibonacci/5
# [0,1,1,2,3]

curl -s http://127.0.0.1:8080/api/v1/fibonacci/0
# []

curl -i http://127.0.0.1:8080/api/v1/fibonacci/-1
# HTTP/1.1 400 Bad Request (application/problem+json)
```

### 2. Trusted-Proxy Simulation

Start the service trusting loopback as the reverse proxy:

```bash
make run-proxy
```

Simulate proxy-injected headers:

```bash
# Missing user header -> 401
curl -i http://127.0.0.1:8080/api/v1/fibonacci/5

# Standard user (max n = 30) -> 200
curl -s -H "X-Forwarded-User: alice" -H "X-Forwarded-Groups: viewer" \
  http://127.0.0.1:8080/api/v1/fibonacci/30

# Standard user requesting n = 31 -> 403
curl -i -H "X-Forwarded-User: alice" -H "X-Forwarded-Groups: viewer" \
  http://127.0.0.1:8080/api/v1/fibonacci/31

# Admin user (max n = 79) -> 200
curl -s -H "X-Forwarded-User: bob" -H "X-Forwarded-Groups: viewer,admin" \
  http://127.0.0.1:8080/api/v1/fibonacci/79
```

Inspect `:9090`:

```bash
curl -s http://127.0.0.1:9090/healthz
curl -s http://127.0.0.1:9090/readyz
curl -s http://127.0.0.1:9090/metrics | grep '^fibonacci_'
```

### 3. Container Build & Run (`FROM scratch`)

Build with Podman (default) or Docker:

```bash
make image
# or with Docker:
make CONTAINER_ENGINE=docker image
```

Run the container:

```bash
podman run --rm -p 8080:8080 -p 9090:9090 fibonacci:dev --auth-disabled
```

The image contains only `/fibonacci`, runs as non-root `10001:10001`, and
exposes HTTP probes on `:9090/healthz` and `:9090/readyz`.

## API Contract

| Endpoint | Method | Description |
| --- | --- | --- |
| `/api/v1/fibonacci/{n}` | `GET` | First `n` Fibonacci numbers from `0` (JSON array) |
| `/healthz` (`:9090`) | `GET` | Liveness probe (`200 OK`) |
| `/readyz` (`:9090`) | `GET` | Readiness probe (`200`, or `503` when draining) |
| `/metrics` (`:9090`) | `GET` | Prometheus / OpenMetrics endpoint |

Error responses use RFC 9457 `application/problem+json` with `request_id`
correlation (`X-Request-ID`).

## Configuration

CLI flags override `FIB_*` environment variables, which override defaults.
Either `--trusted-proxy-cidrs` or `--auth-disabled` is required at startup.

| Flag | Env Var | Default | Description |
| --- | --- | --- | --- |
| `--listen-addr` | `FIB_LISTEN_ADDR` | `:8080` | Public API listen address |
| `--metrics-addr` | `FIB_METRICS_ADDR` | `:9090` | Admin/metrics listen address |
| `--default-max-n` | `FIB_DEFAULT_MAX_N` | `30` | Max `n` for standard callers |
| `--admin-max-n` | `FIB_ADMIN_MAX_N` | `79` | Max `n` for `--admin-role` |
| `--auth-disabled` | *(CLI flag only)* | `false` | Local dev only; no env var |
| `--trusted-proxy-cidrs` | `FIB_TRUSTED_PROXY_CIDRS` | *(empty)* | Trusted proxy CIDRs |
| `--user-header` | `FIB_USER_HEADER` | `X-Forwarded-User` | User identity header |
| `--groups-header` | `FIB_GROUPS_HEADER` | `X-Forwarded-Groups` | Comma-separated roles header |
| `--admin-role` | `FIB_ADMIN_ROLE` | `admin` | Role granting `--admin-max-n` |
| `--log-level` | `FIB_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `--log-format` | `FIB_LOG_FORMAT` | `json` | `json` or `text` |
| `--shutdown-timeout` | `FIB_SHUTDOWN_TIMEOUT` | `10s` | Graceful drain timeout |
| `--read-header-timeout` | `FIB_READ_HEADER_TIMEOUT` | `5s` | HTTP `ReadHeaderTimeout` |
| `--read-timeout` | `FIB_READ_TIMEOUT` | `10s` | HTTP `ReadTimeout` |
| `--write-timeout` | `FIB_WRITE_TIMEOUT` | `15s` | HTTP `WriteTimeout` |
| `--idle-timeout` | `FIB_IDLE_TIMEOUT` | `60s` | HTTP `IdleTimeout` |

## Testing & Verification

```bash
make check
```

Runs `go vet ./...`, `golangci-lint run ./...`, and
`go test -race -count=1 -cover ./...`.

## Architecture Decision Records

Trade-offs are documented in AsciiDoc under [`docs/adr/`](docs/adr/):

- [ADR-0001: Record Architecture Decisions in AsciiDoc](docs/adr/0001-record-architecture-decisions.adoc)
- [ADR-0002: API Contract and Numeric Bounds](docs/adr/0002-api-contract-and-numeric-bounds.adoc)
- [ADR-0003: Trusted-Proxy Authentication and Authorization](docs/adr/0003-trusted-proxy-authentication-and-authorization.adoc)
- [ADR-0004: Observability and Metrics Cardinality Discipline](docs/adr/0004-observability-and-metrics-cardinality.adoc)
