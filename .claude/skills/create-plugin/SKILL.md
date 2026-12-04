---
name: create-module
description: "Add a new datasource module to ethpandaops/panda. Triggers on: add module, new module, create module, add plugin, new plugin, create plugin, add datasource."
argument-hint: <module-name>
disable-model-invocation: true
metadata:
  internal: true
---

# Create New Module

Use this when adding a new integration like ClickHouse, Prometheus, Loki, Dora, or Ethnode.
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

Add `pkg/cli/{name}.go` for the module's `panda {name} ...` commands.

Add these when needed:
- `resources.go` for custom MCP resources
- helper files for schemas, discovery, or API clients
- `pkg/proxy/handlers/{name}_operations.go`
- `pkg/proxy/handlers/{name}_operations_test.go`

## Copy From

- `modules/prometheus/` or `modules/loki/` for simple JSON passthrough APIs
- `modules/clickhouse/` for streamed table results and datasource discovery
- `modules/dora/` or `modules/ethnode/` for external HTTP APIs with curated helpers

## Required Wiring

1. `pkg/app/app.go`
   Add `reg.Add({name}module.New())` in `buildModuleRegistry()`.
2. `pkg/server/operations_<domain>.go`
   Add new server-owned operation handling for the module.
3. `pkg/server/operations_dispatch.go`
   Wire the module's handler into dispatch.
4. `pkg/proxy/server_config.go`
   Add proxy server config translation only if the module needs proxy-held credentials or typed proxy config.
5. `pkg/cli/{name}.go`
   Add the `panda {name}` command group (`GroupID: groupDirect`) with one subcommand per operation, registered in `init()`.

## Architecture Rules

- Do **not** add a new MCP tool. MCP stays at `search`, `query` and `trigger`; to let agents use a new operation over MCP, add it to the operation catalog in `pkg/server/agent.go`.
- Module semantics live in Go.
- A module exposes behavior through server operations, CLI commands, examples, and resources — nothing else.
- Default remote execution path is `POST /api/v1/operations/{module.operation}`.
- Server operation handlers own validation, defaults, routing, and error mapping.
- Upstream-backed bulk data must stay passthrough when possible.
  Do not materialize large tables into row-object JSON in the server.
- Small synthetic/object operations can still return the JSON envelope.
- Credentials stay in the proxy. The server and CLI only see metadata and server runtime tokens.

## Module Contract

Implement `module.Module` from `pkg/module/module.go` and only the optional capability interfaces you need:
- base lifecycle: `Name`, `Init`, `ApplyDefaults`, `Validate`, `Start`, `Stop`
- optional capabilities: `DatasourceInfoProvider`, `ExamplesProvider`, `ResourceProvider`, plus the wiring hooks in the same file (`ProxyAware`, `ProxyDiscoverable`, `CartographoorAware`, `DefaultEnabled`, ...)

## CLI Rules

- Module-specific CLI commands are thin adapters over server operations (`runServerOperation` / `runServerOperationRaw`).
- Do not duplicate validation/default logic already implemented in the server operation handler.
- Pretty-printing belongs in CLI; semantic behavior does not.
- Every command honors the global `--json` / `-o json` output so agents can pipe it into `jq`.
- If the operation returns bulk tables, prefer streaming formats like TSV instead of normalized JSON rows.
- If the operation already returns useful upstream JSON, print that JSON rather than reshaping it.
- Put runnable examples in the command's `Long` help.

## Examples And Resources

- `examples.yaml` holds worked examples a reader runs with the module's `panda` CLI commands; they feed `panda search examples`.
- Add `resources.go` when the module has reference data (datasource details, schemas, network lists) worth reading through MCP resources or `panda read`.

## Checklist

- [ ] New module implements `module.Module`
- [ ] Examples (and resources, if any) are added
- [ ] Server operation handler is wired into `pkg/server/operations_dispatch.go`
- [ ] No new MCP tool was added
- [ ] `panda {name}` commands call operations instead of bespoke transport logic and support `--json`
- [ ] `go test ./...` passes
