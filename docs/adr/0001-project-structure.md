# 0001: Project Structure

## Context

The service needs clear separation between entrypoints, domain logic, infrastructure adapters, tests, deployment assets, and architectural decisions.

## Decision

Use a standard Go service layout:

- `cmd/gateway` for the executable entrypoint
- `internal/*` for application packages
- `test` for broader test assets
- `deploy` for container and deployment manifests
- `docs/adr` for architecture decision records

## Consequences

The structure keeps production code isolated and leaves room to grow without large early refactors.
