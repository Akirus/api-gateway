# 0003: Proxy Routing Approach

## Context

The assignment requires the gateway to proxy requests to configurable backend services and to support path-based routing.

The current project already uses YAML configuration and defines proxy routes as path prefixes with upstream host lists. The routing approach should match that structure directly and remain compatible with per-route retries and circuit-breaker state.

## Decision

Use path-prefix routing backed by explicit route entries in configuration.

Each configured route contains:

- `path_prefix`
- a list of upstream host endpoints

At request time:

- the gateway matches the incoming request path against configured prefixes
- the longest matching prefix wins
- the full request path is forwarded unchanged to the selected upstream
- each route maintains its own upstream pool
- upstreams inside that pool are selected with in-memory round-robin
- open circuit breakers are skipped during upstream selection

## Consequences

Benefits:

- configuration maps directly to the routing problem the gateway needs to solve
- different API areas can be routed to different upstream pools
- longest-prefix matching keeps the behavior predictable when routes overlap
- route-local upstream pools integrate cleanly with retries and per-upstream circuit breakers

Tradeoffs:

- route matching is still static and configuration-driven, not discovery-driven
- upstream selection state is local to each gateway instance
- there is not yet a richer policy layer for weighted routing, traffic splitting, or header-based routing

Why not use a dynamic routing registry:

- the assignment does not require service discovery or dynamic control-plane integration
- static YAML routes keep the implementation explicit and easy to review
- the current project benefits more from a predictable route table than from adding more routing infrastructure early
