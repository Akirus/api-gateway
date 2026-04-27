# 0009: Integration Testing Strategy

## Context

The gateway now depends on several cooperating runtime components:

- the gateway service itself
- Redis
- multiple upstream proxy destinations

The integration scenarios that matter are stack-level behaviors, not only isolated package interactions. In particular, the project needs end-to-end tests for:

- token creation through the admin API
- token expiry and authorization failures
- distributed Redis-backed rate limiting
- proxy routing across multiple upstream containers
- resilience when one upstream container is stopped

## Options Considered

### Testcontainers

Benefits:

- programmatic lifecycle control from Go tests
- isolated per-test environments
- easy to stop, restart, and reconfigure individual runtime components during a test
- strong fit for both focused dependency tests and multi-container integration scenarios

Tradeoffs:

- more test setup code than delegating stack orchestration to a compose file
- the container topology must be described in test code
- the test harness becomes part of the application codebase and needs maintenance

### Docker Compose

Benefits:

- reuses a familiar local stack definition
- can be convenient for manual end-to-end verification
- keeps container topology outside the Go test harness

Tradeoffs:

- test orchestration depends on external Docker Compose commands
- lifecycle control is less direct from Go tests
- tests are more suite-oriented and less isolated
- dynamic setup and teardown is less ergonomic than programmatic container control

## Decision

Use testcontainers for the project’s integration tests.

The integration suite will:

- start Redis, the gateway, and upstream containers programmatically from Go tests
- exercise the gateway through real HTTP APIs
- create tokens through the admin endpoint
- verify proxy, auth, expiry, and rate-limiting behavior
- stop one upstream container and verify the gateway still works with the remaining destination

The integration tests will remain black-box from the HTTP perspective, but container lifecycle will be managed directly from the test harness instead of shelling out to Compose.

## Consequences

Benefits:

- the tests stay inside the Go test workflow
- container lifecycle is explicit, programmable, and easy to vary per test
- multi-container failure scenarios can be expressed without external orchestration scripts
- individual tests can build only the dependencies they actually need

Tradeoffs:

- tests are still slower than package-level tests
- CI environments must support Docker container execution
- the test harness is more elaborate than simply invoking a compose stack

Why not Docker Compose:

- Docker Compose is useful for manual stack runs, but it pushes lifecycle management outside the Go test process
- this project needs controllable integration scenarios such as stopping one upstream container mid-test and observing the gateway behavior immediately
- testcontainers gives cleaner per-test orchestration and better automation ergonomics for those scenarios
