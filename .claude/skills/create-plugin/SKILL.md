---
name: create-module
description: "Add a new datasource module to ethpandaops/panda. Triggers on: add module, new module, create module, add plugin, new plugin, create plugin, add datasource."
argument-hint: <module-name>
disable-model-invocation: true
metadata:
  internal: true
---

# Create New Module

Use this when adding a new integration like ClickHouse, Prometheus, Dora, or Ethnode.
The architecture is **module + server operations**, not plugins + bespoke proxy endpoints.

## Files To Create

Create the module folder:

```text
modules/{name}/
├── config.go
├── module.go
├── examples.go
└── examples.yaml
```

Add these when needed:
- `resources.go` for custom MCP resources
- helper files for schemas, discovery, or API clients
- `pkg/proxy/handlers/{name}_operations.go`
- `pkg/proxy/handlers/{name}_operations_test.go`

## Copy From

- `modules/prometheus/` for simple JSON passthrough APIs
- `modules/clickhouse/` for streamed table results and datasource discovery
- `modules/dora/` or `modules/ethnode/` for external HTTP APIs with curated helpers

## Required Wiring

1. `pkg/app/app.go`
   Add `reg.Add({name}module.New())` in `buildModuleRegistry()`.
2. `pkg/server/operations_<domain>.go`
   Add new server-owned operation handling for the module.
3. `pkg/operations/operations.go`
   Declare each operation with its arguments; bind them in `operationBindings()` in `pkg/server/operations_dispatch.go`.
4. `pkg/proxy/server_config.go`
   Add proxy server config translation only if the module needs proxy-held credentials or typed proxy config.
5. `pkg/cli/operations.go`
   Add the module's group to `operationGroups`; its `panda {name} ...` commands are generated.

## Architecture Rules

- Do **not** add a new MCP tool. MCP stays at `search`, `query` and `trigger`; to let agents use a new operation over MCP, set `Agent` in its definition.
- Module semantics live in Go.
- A module exposes behavior through server operations, CLI commands, examples, and resources — nothing else.
- Run operations with `POST /api/v2/operations/{module.operation}`.
- Server operation handlers own validation, defaults, routing, and error mapping.
- Upstream-backed bulk data must stay passthrough when possible.
  Do not materialize large tables into row-object JSON in the server.
- An upstream's JSON goes to the caller unchanged; a Go result type is only for answers panda creates.
- Credentials stay in the proxy. The server and CLI only see metadata and server runtime tokens.

## Module Contract

Implement `module.Module` from `pkg/module/module.go` and only the optional capability interfaces you need:
- base lifecycle: `Name`, `Init`, `ApplyDefaults`, `Validate`, `Start`, `Stop`
- optional capabilities: `DatasourceInfoProvider`, `ExamplesProvider`, `ResourceProvider`, plus the wiring hooks in the same file (`ProxyAware`, `ProxyDiscoverable`, `CartographoorAware`, `DefaultEnabled`, ...)

## CLI Rules

- Commands are generated from the operation definitions. Write one by hand only for local or multi-step work, and call operations from it with `callOperation`.
- Text output is a generic table or JSON; do not add per-command rendering.

## Examples And Resources

- `examples.yaml` holds worked examples a reader runs with the module's `panda` CLI commands; they feed `panda search examples`.
- Add `resources.go` when the module has reference data (datasource details, schemas, network lists) worth reading through MCP resources or `panda read`.

## Checklist

- [ ] New module implements `module.Module`
- [ ] Examples (and resources, if any) are added
- [ ] Operations are declared in `pkg/operations` and bound in `pkg/server`
- [ ] No new MCP tool was added
- [ ] `panda {name} --help` lists the generated commands
- [ ] `go test ./...` passes
