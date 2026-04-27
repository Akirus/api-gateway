# 0002: Chi Router Choice

## Context

The gateway needs HTTP routing, middleware composition, health endpoints, and later path-based proxying under `/api/v1/*`.

Go's standard library already provides strong HTTP primitives through `net/http`, so adding a router dependency should be justified by clearer structure or lower implementation cost.

## Decision

Use `github.com/go-chi/chi/v5` as the HTTP router instead of building the routing layer directly on top of `net/http`.

## Consequences

Benefits:

- Chi keeps route registration concise and readable as the number of endpoints grows.
- Middleware composition is first-class and maps well to gateway concerns such as authentication, rate limiting, logging, and request IDs.
- Nested routing and path parameters are straightforward, which will help when proxy routes and operational endpoints expand.
- Chi stays close to the `net/http` model, so handlers and middleware remain standard Go HTTP components.

Tradeoffs:

- The service now depends on a third-party routing package.
- For the current tiny endpoint set, `net/http` alone would be sufficient.

Why not native only:

- A pure `net/http` approach would work, but route grouping and middleware composition would become more manual as the gateway grows.
- This project benefits more from a small, idiomatic router than from avoiding one lightweight dependency.
