# Repository Guide

This file provides guidance to coding agents working in this repository.

## Project Overview

ethpandaops/panda is a server + proxy system for Ethereum analytics. The server is the only product API boundary for `panda` and MCP clients, and delegates credentialed upstream access to a separate proxy.

The architecture is:
- `panda` talks to `server`
- `server` routes through `proxy`/`proxies`
- each `proxy` talks to the datasources it advertises

Modules provide integration-specific metadata and behavior for ClickHouse, Prometheus, Loki, Dora, Forky, Ethnode, EVM, CBT, Benchmarkoor, Tracoor, and block archive.

See `docs/architecture.md` for the canonical boundary definition.

## Architectural Guardrails

- `server` is the product API boundary for `panda` and MCP clients
- `proxy` is a thin credentialed upstream gateway, not a product operations API
- module behavior is exposed through server operations, CLI commands, examples, resources, and search; do not add per-module MCP tools
- datasource identity is owned by the proxy route that advertised it; modules initialize from proxy discovery
- rendered content (resources, examples, getting-started, error hints) is written in CLI voice: it tells the reader which `panda` command to run

## Supported Deployment Modes

Three deployment modes are supported:

1. all local: `panda -> local server -> local proxy`
2. local server + hosted proxy: `panda -> local server -> hosted proxy`
3. hosted panda for agents: `agent -> hosted server -> proxy` (see `docs/architecture.md`)

## Commands

```bash
# Build
make build                    # Build panda-server + panda
make build-proxy             # Build standalone proxy binary
make docker                   # Build Docker image
make install                  # Install panda-server + panda binaries into GOBIN

# Test
make test                     # Run tests with race detector
make test-coverage            # Run tests with coverage report
go test -race -v ./pkg/server/...   # Run tests for a single package

# Lint and format
make lint                     # Run golangci-lint (v2 config)
make lint-fix                 # Run golangci-lint with auto-fix
make fmt                      # Format code (gofmt -s)
make vet                      # Run go vet

# Run
make run                      # Build + run server
docker compose up -d          # Full local stack: server + proxy

# CLI (requires a running server)
./panda datasources                          # List available datasources
./panda schema                               # Show ClickHouse table schemas
./panda clickhouse query-raw <datasource> "SELECT 1"  # Run a ClickHouse query
./panda upload report.html                   # Share a file via a preview page
./panda search examples "block count"        # Semantic search examples
./panda search runbooks "finality delay"     # Semantic search runbooks

# Evaluation tests (in tests/eval/)
cd tests/eval && uv sync
uv run python -m scripts.eval --tags smoke                # single-pass eval (CI smoke uses this)
uv run python -m scripts.eval                             # full eval over every case in cases/*.yaml
uv run python -m scripts.harden                           # same harness, wrapped in the optimization loop
uv run python -m scripts.repl
```

## Architecture

### Key Components

- **App kernel** (`pkg/app/`): Shared server-side initialization for the module registry, proxy client, cartographoor, and search indices
- **Server** (`pkg/server/`, `cmd/server/`): Product HTTP API for `panda`, the MCP endpoint (SSE + streamable-http), and resource/tool registration
- **CLI** (`pkg/cli/`, `cmd/panda/`): HTTP client for the server API with human-friendly output
- **Credential proxy** (`pkg/proxy/`, `cmd/proxy/`): Trust boundary that holds datasource credentials and executes raw upstream requests on behalf of the server
- **Modules** (`modules/`): Per-integration packages that provide config, examples, docs, resources, and server-side operation behavior

### Data Flow

1. `panda` calls `server` operations over the product HTTP API; MCP clients read resources and call `search` on `/mcp`
2. `server` runs the operation through the owning module
3. `server` routes through the proxy client/router for credentialed upstream access to ClickHouse, Prometheus, Loki, Ethnode, and Benchmarkoor

### Module System

Twelve compiled-in modules are registered in `pkg/app/app.go`:
- `clickhouse`
- `prometheus`
- `loki`
- `dora`
- `forky`
- `ethnode`
- `cbt`
- `benchmarkoor`
- `tracoor`
- `block_archive`
- `evm`
- `datasets` (dataset knowledge packs, lives in `datasets/` at the repo root)

Each module implements `module.Module` in `pkg/module/module.go`. Optional capability interfaces live alongside it in `pkg/module/module.go`.
- `ProxyAware` — receives proxy client for proxy-backed operations
- `ProxyDiscoverable` — initializes from discovered datasources
- `CartographoorAware` — receives network discovery client
- `DefaultEnabled` — activates without explicit config (e.g., dora)
- provider interfaces such as datasource info, examples, and resources are optional and capability-based

Datasource identity is owned by the proxy that advertised it. Modules that implement `ProxyDiscoverable` initialize from discovered datasources. The proxy client refreshes datasource info every 60 seconds by default (the embedded local proxy polls every 5 seconds).

### Server Startup Order

1. Module registry (register all compiled-in modules, no init yet)
2. Proxy client/router (initial datasource discovery + background refresh every 60s by default; embedded local proxy every 5s)
3. Module initialization (proxy discovery or DefaultEnabled)
4. Inject proxy into `ProxyAware` modules and start modules
5. Cartographoor client
6. Semantic search runtime
7. MCP tool registry: `search`
8. MCP resource registry
9. Background discovery refresh armed (module activation/resource registration for datasources that appear later; inert during build)
10. Product HTTP API

### Public Surfaces

MCP tools (exactly 1 — this is intentional and must not be expanded; do not add new MCP tools):
- `search`

Hosted mode (`hosted:` config) is the one exception: its MCP surface is `search`, `query` and, for connections allowed to start workflows, `trigger`, defined in `pkg/server/hosted.go` over a fixed catalog of operations. Keep it at these three tools.

MCP clients get resources and `search`; they cannot query data. Module behavior is exposed through server operations, CLI commands, examples, resources, and search, and all of that content tells the reader which `panda` command to run. There are no per-module MCP tools — the `panda` CLI is the universal interface.

CLI commands and groups include:
- `auth`
- `benchmarkoor`
- `block-archive`
- `build` (GitHub Actions Docker image builder)
- `cbt`
- `clickhouse`
- `config`
- `datasets`
- `datasources`
- `devnets`
- `dora`
- `ethnode`
- `evm` (faucet claims and local wallets)
- `forky`
- `getting-started`
- `init`
- `loki`
- `networks`
- `prometheus`
- `read`
- `resources`
- `schema`
- `search`
- `server`
- `tracoor`
- `upgrade`
- `upload`
- `version`
- `workflow` (dispatch allowlisted GitHub Actions workflows)

The proxy is a separate binary, built with `make build-proxy`.

## Configuration

Runtime config files:
- `config.yaml` — server config (copy from `config.example.yaml`)
- `proxy-config.yaml` — credential proxy config (copy from `proxy-config.example.yaml`)

Installed CLI config lookup order:
- `--config`
- `$PANDA_CONFIG` or `$ETHPANDAOPS_CONFIG`
- `~/.config/panda/config.yaml`
- `./config.yaml`

`panda init` creates `~/.config/panda/config.yaml` with `server.url`.

Key config sections:

```yaml
server:
  base_url: "http://localhost:2480"

proxies:
  - name: "hosted"
    url: "https://panda-proxy.ethpandaops.io"
    auth:
      mode: "oidc" # or "oauth"
      issuer_url: "https://panda-proxy.ethpandaops.io"
      client_id: "panda"

local_proxy:
  enabled: true
  clickhouse:
    - name: "local-kurtosis"
      host: "host.docker.internal"
      port: 18123
      database: "otel"
      autodiscover: true
      autodiscover_interval: 10s
```

Environment variables are substituted using `${VAR_NAME}` or `${VAR_NAME:-default}` syntax.

`local_proxy` is an in-process loopback proxy for local datasources. It is enabled by default and runs unauthenticated. The deprecated single `proxy:` form is still accepted when used alone and is promoted to `proxies[0]`; setting both `proxy:` and `proxies:` is an error.

## Project Layout

```text
cmd/server/        # Server binary entry point (panda-server)
cmd/panda/         # CLI binary entry point (panda)
cmd/proxy/         # Credential proxy binary entry point
pkg/
  app/             # Shared server-side application kernel
  attribution/     # Caller attribution (on-behalf-of) carried CLI -> server -> proxy
  cli/             # CLI command definitions
  module/          # Module interface and registry
  server/          # Server builder, HTTP API, MCP transport
  proxy/           # Proxy client/server, auth, handlers
  tool/            # MCP tool definitions and handlers
  resource/        # MCP resource definitions
  auth/            # OAuth/JWT client and storage
  embedding/       # Remote embedding client for semantic search
  config/          # Configuration loading and validation
  observability/   # Prometheus metrics
  types/           # Shared data types
datasets/          # Dataset knowledge packs (content-only module)
modules/
  clickhouse/      # ClickHouse module
  prometheus/      # Prometheus module
  loki/            # Loki module
  dora/            # Dora module
  forky/           # Forky module
  ethnode/         # Ethnode module
  evm/             # EVM module (faucet, wallets)
  cbt/             # CBT module
  benchmarkoor/    # Benchmarkoor module
  tracoor/         # Tracoor module
  block_archive/   # Block archive module
runbooks/          # Embedded markdown runbooks
tests/eval/        # LLM evaluation harness
docs/              # Deployment architecture docs
```

## Local Development

1. `cp config.example.yaml config.yaml`
2. `cp proxy-config.example.yaml proxy-config.yaml`
3. `docker compose up -d`

Main local stack (`docker-compose.yaml`):
- `server` on port `2480`
- `proxy` on port `18081`

By default docker compose publishes those ports on `127.0.0.1`.

## Deployment

See `docs/deployments.md` for supported deployment shapes. The intended boundary stays the same in each mode:
- clients talk to `server`
- `server` routes through `proxy`/`proxies`
- each `proxy` talks to the datasources it advertises
