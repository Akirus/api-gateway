# 0004: Proxy Retry Policy

## Context

The gateway needs to proxy requests across multiple upstream hosts, and some upstream failures should be retried.

Retry behavior must respect HTTP method semantics. Retrying a non-idempotent request such as `POST` can duplicate side effects and is not acceptable as a default policy.

## Decision

Implement proxying with an explicit `http.Client` request execution loop instead of centering the design on `httputil.ReverseProxy`.

Retry policy:

- `GET` requests may be retried on transport failures and upstream `5xx` responses.
- `POST` requests are not retried.
- The number of `GET` retries is configurable through `PROXY_GET_RETRIES`.
- Upstream request timeout is configurable through `PROXY_REQUEST_TIMEOUT`.

## Consequences

Benefits:

- Retry behavior is explicit and testable.
- The design is a better fit for future circuit-breaker logic, because request execution and upstream outcome handling are under direct control.
- Non-idempotent requests are protected from accidental duplicate execution.

Tradeoffs:

- The proxy implementation is more manual than a minimal `httputil.ReverseProxy` setup.
- Hop-by-[0005-circuit-breaker-strategy.md](0005-circuit-breaker-strategy.md)hop header handling and other proxy details must be managed deliberately as the implementation evolves.

Why not use `httputil.ReverseProxy`:

- It is a good fit for straightforward forwarding, but retries plus future breaker logic require tighter control over each outbound attempt.
- An explicit execution loop makes per-attempt target selection, retry limits, and response-based decisions easier to reason about.
