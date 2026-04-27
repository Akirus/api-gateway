# 0005: Circuit Breaker Strategy

## Context

The gateway proxies requests across multiple upstream hosts. Some hosts can become unhealthy because of transport failures or repeated upstream `5xx` responses.

Without a circuit breaker, the gateway would continue sending traffic to obviously failing hosts on every round-robin pass. That increases latency, amplifies retries, and wastes capacity on destinations that are already known to be unhealthy.

## Decision

Use a per-upstream in-memory circuit breaker inside the proxy layer.

Breaker behavior:

- each upstream host has its own breaker state
- transport errors count as failures
- upstream `5xx` responses count as failures
- `2xx`, `3xx`, and `4xx` responses count as successes for breaker purposes
- the breaker opens after `CB_FAILURE_THRESHOLD` consecutive failures
- open breakers stay open for `CB_OPEN_TIMEOUT`
- after the cooldown, the breaker transitions to half-open
- half-open allows up to `CB_HALF_OPEN_MAX_REQUESTS` probe requests
- a successful probe closes the breaker
- a failed probe immediately reopens the breaker

## Consequences

Benefits:

- obviously unhealthy hosts are skipped during target selection
- retries are more likely to land on healthy upstreams
- breaker state is isolated per destination, which matches the round-robin destination model
- the implementation stays simple and local to the proxy package

Tradeoffs:

- breaker state is per gateway process, not shared across instances
- hosts may be considered healthy by one instance and open by another
- the breaker currently uses a simple consecutive-failure rule rather than a rolling error-rate model

Why not distributed breaker state:

- the assignment does not require distributed breaker coordination
- local breaker state is much simpler to reason about and avoids introducing Redis coordination for a feature that may not justify the operational cost
- per-instance breaker behavior is usually an acceptable first step for small gateway deployments
