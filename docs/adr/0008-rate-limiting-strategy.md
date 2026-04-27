# 0008: Rate Limiting Strategy

## Context

The task requires per-token rate limiting and notes that synchronization across multiple gateway instances is desirable when implemented.

The current project already stores token metadata in Redis and uses Redis-backed authorization. That makes Redis the natural place to keep distributed rate-limiting state as well.

The gateway needs a rate limiter that:

- works consistently across multiple gateway instances
- enforces limits per API token
- avoids race conditions under concurrent requests
- is straightforward to explain and test

## Options Considered

### Fixed window

Example approach:

- key per token and time window
- `INCR`
- `EXPIRE`

Benefits:

- simplest Redis implementation
- fast and cheap
- easy to reason about operationally

Tradeoffs:

- allows bursts at window boundaries
- less fair than smoother algorithms

### Sliding window log

Example approach:

- sorted set of request timestamps per token
- remove old timestamps
- count current window
- add current request timestamp

Benefits:

- accurate rate-limit decisions
- better fairness than fixed window

Tradeoffs:

- higher Redis memory usage
- more Redis CPU work
- usually needs Lua for atomicity

### Sliding window counter

Example approach:

- store counters in smaller time buckets
- sum recent buckets to estimate current window usage

Benefits:

- cheaper than storing every request timestamp

Tradeoffs:

- more complex than fixed window
- still an approximation

### Token bucket

Example approach:

- store current token count
- store last refill timestamp
- refill over time
- consume one token per allowed request

Benefits:

- supports controlled bursts
- smooth behavior under steady traffic
- widely used for API gateways
- maps well to per-token limits
- Memory-efficient

Tradeoffs:

- needs atomic refill-and-consume behavior

### Leaky bucket

Example approach:

- drain requests at a fixed rate
- reject when the bucket is full

Benefits:

- smooth output rate

Tradeoffs:

- less natural than token bucket for API quota semantics
- not a strong fit for this gateway’s token-oriented model

## Decision

Use a Redis-backed token bucket implemented with Lua.

The Redis Lua script will atomically:

- load current token-bucket state for the API token
- refill tokens based on elapsed time
- clamp tokens to bucket capacity
- consume one token when enough capacity is available
- return allow/deny plus remaining state

Rate-limiter state will be stored in Redis so all gateway instances observe the same limit progression for a token.

## Consequences

Benefits:

- distributed behavior across gateway instances
- atomic updates without race conditions
- better burst handling than fixed window
- cleaner API-gateway semantics than leaky bucket
- lower Redis memory cost than a sliding-window log

Tradeoffs:

- more implementation complexity than fixed window
- requires maintaining a Lua script and script integration code
- debugging can be slightly less straightforward than simple `INCR`-based counters

Why not fixed window:

- it is simpler, but it produces weaker behavior around window boundaries
- the gateway benefits from smoother per-token control than a reset-based counter

Why not sliding-window log:

- it is more accurate, but the additional Redis memory and request-time bookkeeping are not justified for this project

Why token bucket with Lua:

- token bucket is a strong fit for API request limiting
- Lua gives atomic refill-and-consume behavior in Redis
- it balances fairness, burst support, and operational simplicity better than the alternatives for this codebase
