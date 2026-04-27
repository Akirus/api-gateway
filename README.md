# API Gateway Task

Implementation of the API gateway assignment described in [REQUIREMENTS.MD](./REQUIREMENTS.MD).

## Overview

This service is a Go-based API gateway that:

- proxies requests to configurable backend services
- validates bearer tokens stored in Redis
- authorizes requests against per-token allowed routes
- enforces distributed per-token rate limiting with Redis and Lua
- retries retryable upstream failures for `GET` requests
- uses per-upstream circuit breakers during proxy selection
- exposes Prometheus-compatible metrics

Current stack:

- Go 1.26 with toolchain pin `go1.26.2`
- Chi router
- Redis 8.6
- YAML-based configuration

## Implemented Features

- `GET /healthz` liveness endpoint
- `GET /readyz` readiness endpoint
- `GET /metrics` Prometheus metrics endpoint
- `POST /admin/tokens` admin endpoint for token creation
- `GET|POST|... /api/v1/*` protected proxy endpoint
- path-based routing by longest matching prefix
- Redis-backed token storage
- Redis-backed distributed rate limiting using a Lua token bucket
- round-robin upstream selection per route
- per-upstream in-memory circuit breaker
- retry policy for `GET` on transport errors and upstream `5xx`

## Architecture

### Request flow

1. Request enters the gateway.
2. `/api/v1/*` routes are protected by bearer-token auth middleware.
3. The token is loaded from Redis and checked for:
   - existence
   - expiry
   - allowed route access
4. The authorized token is passed to rate-limiting middleware.
5. The rate limiter evaluates the token bucket in Redis through Lua.
6. The proxy selects the longest matching route and forwards to one upstream.
7. Upstream selection uses round-robin and skips open circuit breakers.

### Token model

Stored token payload:

```json
{
  "api_key": "xxx-xxx-xxx",
  "rate_limit": 100,
  "expires_at": "2024-12-31T23:59:59Z",
  "allowed_routes": [
    "/api/v1/users/*",
    "/api/v1/products/*"
  ]
}
```

### Rate limiting

- Distributed through Redis
- Implemented as a token bucket
- Uses Redis Lua for atomic refill-and-consume
- Token `rate_limit` is treated as bucket capacity within the configured rate-limit window

Example:

- `rate_limit: 100`
- `rate_limit.window: 1m`

means the token bucket has capacity `100` and refills across a 1-minute window.

## Metrics

The gateway exposes Prometheus metrics at `/metrics`.

Current metric families:

- `gateway_http_requests_total`
  Labels: `method`, `route`, `status`
  Total HTTP requests handled by the gateway.
- `gateway_http_request_duration_seconds`
  Labels: `method`, `route`
  End-to-end HTTP request duration histogram for gateway handlers.
- `gateway_auth_requests_total`
  Labels: `outcome`
  Authorization outcomes such as `authorized`, `missing_token`, `invalid_token`, `forbidden`, and internal auth errors.
- `gateway_rate_limit_requests_total`
  Labels: `outcome`
  Rate-limit outcomes such as `allowed`, `rejected`, `missing_token_context`, and internal limiter errors.
- `gateway_proxy_upstream_requests_total`
  Labels: `route`, `upstream`, `status`
  Individual upstream proxy attempts, including retry attempts. `status` is the upstream HTTP status code or `error` for transport failures.
- `gateway_proxy_upstream_request_duration_seconds`
  Labels: `route`, `upstream`
  Duration histogram for each upstream proxy attempt.
- `gateway_proxy_retries_total`
  Labels: `route`, `reason`
  Retry attempts grouped by retry reason such as `5xx` or `transport_error`.
- `gateway_proxy_failovers_total`
  Labels: `route`
  Requests that succeeded after the first upstream attempt failed and another upstream handled the response.
- `gateway_circuit_breaker_transitions_total`
  Labels: `upstream`, `from`, `to`
  Circuit-breaker state transitions per upstream.
- `gateway_circuit_breaker_state`
  Labels: `upstream`
  Current circuit-breaker state gauge per upstream where `0=closed`, `1=open`, and `2=half-open`.

Labeling notes:

- `route` uses configured route patterns such as `/api/v1/echo`, not raw request paths.
- `upstream` uses the upstream host:port.
- token values and raw paths are intentionally not used as labels to avoid high-cardinality metrics.

## Configuration

Main configuration lives in [config.yaml](./config.yaml).

Environment overrides:

- `CONFIG_PATH`: path to config file, default `config.yaml`
- `ADMIN_SECRET`: overrides `admin.secret`
- `PORT`: overrides `http.port`
- `REDIS_ADDR`
- `REDIS_USERNAME`
- `REDIS_PASSWORD`
- `REDIS_DB`

Current config shape:

```yaml
admin:
  secret: change-me-for-local-dev

redis:
  addr: redis:6379
  username: ""
  password: ""
  db: 0

http:
  port: "8080"

rate_limit:
  window: 1m

proxy:
  request_timeout: 5s
  get_retries: 2
  cb_failure_threshold: 3
  cb_open_timeout: 30s
  cb_half_open_max_requests: 1
  routes:
    - path_prefix: /api/v1/echo
      upstreams:
        - http://echo:8080
        - http://echo2:8080
```

## Running Locally

Start the stack:

```bash
docker compose up --build
```

The default local admin secret is:

```text
change-me-for-local-dev
```

Check readiness:

```bash
curl http://localhost:8080/readyz
```

Prometheus is available at `http://localhost:9090`.

## Example Flow

Create a token:

```bash
curl -X POST http://localhost:8080/admin/tokens \
  -H 'Content-Type: application/json' \
  -H 'X-Admin-Secret: change-me-for-local-dev' \
  -d '{
    "rate_limit": 10,
    "expires_at": "2099-01-01T00:00:00Z",
    "allowed_routes": ["/api/v1/echo/*"]
  }'
```

Use the returned `api_key` as a bearer token:

```bash
curl http://localhost:8080/api/v1/echo/hello \
  -H 'Authorization: Bearer <api_key>'
```

Expected result:

- request is authorized through Redis-backed token lookup
- rate limiting is applied
- response is proxied from one of the configured echo upstreams

## Error Behavior

Current behavior:

- missing or invalid bearer token: `401`
- expired token: `401`
- route not allowed for token: `403`
- rate limit exceeded: `429`
- no matching proxy route: `404`
- upstream transport failure after retries: `502`

Rate-limited responses include:

- `X-RateLimit-Limit`
- `X-RateLimit-Remaining`
- `X-RateLimit-Reset`
- `Retry-After`

## Tests

Unit and package tests:

```bash
make test
```

Integration tests:

```bash
make test-integration
```

Integration tests use `testcontainers-go` and cover black-box scenarios such as:

- token creation through the admin API
- successful authorized proxying
- invalid token rejection
- forbidden route rejection
- token expiry
- distributed rate limiting
- resilience after one upstream container is stopped

Note: integration tests require Docker daemon access.

## Helm

A minimal Helm chart is available at [deploy/helm/api-gateway](./deploy/helm/api-gateway).

It currently includes:

- Deployment
- Service
- ConfigMap for `config.yaml`
- Secret for the admin secret

The chart assumes Redis is provided externally or by separate infrastructure. Render it locally with:

```bash
make helm-template
```

## ECS Example

An example ECS task definition is available at [deploy/ecs/task-definition.json](./deploy/ecs/task-definition.json).

It is intentionally just a deployment example:

- placeholders such as account ID, region, and role ARNs must be replaced
- it assumes the image is published to ECR
- it assumes config and secrets are provided by surrounding AWS infrastructure

## Design Decisions

Architecture decisions are documented in [docs/adr](./docs/adr):

- [0001 Project Structure](./docs/adr/0001-project-structure.md)
- [0002 Chi Router Choice](./docs/adr/0002-chi-router-choice.md)
- [0003 Proxy Routing Approach](./docs/adr/0003-proxy-routing-approach.md)
- [0004 Proxy Retry Policy](./docs/adr/0004-proxy-retry-policy.md)
- [0005 Circuit Breaker Strategy](./docs/adr/0005-circuit-breaker-strategy.md)
- [0006 Configuration Strategy](./docs/adr/0006-configuration-strategy.md)
- [0007 Token Storage Model](./docs/adr/0007-token-storage-validation-model.md)
- [0008 Rate Limiting Strategy](./docs/adr/0008-rate-limiting-strategy.md)
- [0009 Integration Testing Strategy](./docs/adr/0009-integration-testing-strategy.md)

Key choices:

- Opaque Redis-backed tokens instead of JWT
- YAML config with explicit env overrides instead of Viper
- Path-prefix routing with longest-prefix match
- Explicit `http.Client` proxy flow instead of `httputil.ReverseProxy`
- Redis Lua token bucket for distributed rate limiting
- `testcontainers-go` for integration tests

## Requirement Notes

Some implementation choices intentionally follow the wording of the assignment closely:

- token data is stored in Redis, as requested
- route authorization is based on `allowed_routes`
- rate limiting is per token
- path-based routing is implemented through configured route prefixes

One requirement ambiguity noted in [REQUIREMENTS.MD](./REQUIREMENTS.MD) is that the required endpoint section shows `POST /api/v1/*`, while the proxy requirement itself implies broader HTTP method support. The current implementation supports multiple methods and applies the retry policy only to `GET`.

## Current Tradeoffs

- Admin token creation is protected by a shared secret header, which is acceptable for this exercise but not ideal for production identity management.
- Circuit breaker state is per gateway process, not distributed.
- Route configuration is static YAML, not discovery-driven.
