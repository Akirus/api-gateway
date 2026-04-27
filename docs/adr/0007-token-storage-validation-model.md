# 0007: Token Storage Model

## Context

The task explicitly requires access tokens to be stored in Redis together with their rate limits, expiry, and allowed routes.

The gateway therefore needs a token model that supports:

- lookup on every request
- route authorization checks
- expiry handling
- simple revocation

## Decision

Use opaque bearer tokens whose metadata is stored in Redis.

The Redis value stores the token payload:

- `api_key`
- `rate_limit`
- `expires_at`
- `allowed_routes`

The gateway reads token data from Redis during authorization instead of treating the token itself as a self-contained JWT.

## Consequences

Benefits:

- aligns directly with the task requirement that tokens are stored in Redis
- tokens can be revoked easily by deleting or updating Redis entries
- token metadata can be changed without reissuing a signed token
- authorization and future rate-limiting logic can share the same source of truth

Tradeoffs:

- every authorized request depends on Redis availability and adds Redis read load
- token validation is no longer self-contained inside the gateway process
- latency is slightly higher than purely local JWT verification

Why not JWT:

- JWT would reduce Redis reads because claims can be verified locally after signature validation
  however, JWT would shift more work into token parsing and signature verification on every request
- revocation is more complicated with JWT because already-issued tokens remain valid until expiry unless an additional revocation store is introduced
- most importantly, the task explicitly calls for token data to be stored in Redis, so opaque Redis-backed tokens are the more direct fit
