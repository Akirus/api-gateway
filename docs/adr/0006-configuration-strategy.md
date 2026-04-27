# 0006: Configuration Strategy

## Context

The gateway started with a small set of environment variables, but path-based routing introduces structured data such as route prefixes and per-route upstream lists.

Encoding that shape entirely in environment variables would be awkward and difficult to maintain.

## Decision

Use a YAML configuration file as the primary configuration source and keep environment variables only for bootstrap and simple overrides.

Current approach:

- `config.yaml` is the default configuration file
- `CONFIG_PATH` can point to a different config file
- `PORT` can override `http.port`

The configuration is loaded into typed Go structs in `internal/config` using `gopkg.in/yaml.v3`.

## Consequences

Benefits:

- route definitions stay readable and easy to extend
- configuration structure maps directly to typed Go models
- config resolution remains explicit without introducing a larger abstraction layer

Tradeoffs:

- configuration is no longer fully self-contained in environment variables
- deployments must provide a config file in addition to runtime env values

Why not Viper:

- the current configuration needs are well covered by direct YAML decoding plus a few explicit env overrides
- explicit loading is easier to reason about and debug in a small codebase
- introducing Viper would add more behavior and indirection than this project currently needs
