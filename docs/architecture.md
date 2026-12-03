# Architecture

This document defines the supported architecture and responsibility boundaries for the repo.

## Product Boundary

```text
panda / MCP client -> server -> proxy router -> proxy/proxies -> upstream datasources
                                       |
                                       -> embedded local proxy -> local datasources
```

- `panda` and MCP clients are the only user or agent entry points.
- `server` is the only product API boundary.
- `proxy` is not a product API. It is an internal credentialed gateway, and the server may route across multiple configured proxies plus an embedded local proxy.
- MCP clients get resources and the `search` tool; querying data goes through the `panda` CLI.

## Responsibilities

### `server`

`server` owns all product behavior:

- MCP transports and HTTP API
- the `search` MCP tool
- server-owned operation semantics and response shaping
- module lifecycle, docs, examples, resources, and availability
- semantic search runtime and indices
- auth bootstrap metadata for hosted proxy access

If a change affects product semantics, defaults, validation, output shape, or the user-facing contract, it belongs in `server`.

### `proxy`

`proxy` is intentionally thin. Each proxy route owns:

- datasource identity and credentials for the datasources it advertises
- datasource discovery via `GET /datasources` (authenticated, returns metadata without credentials)
- hosted auth control plane for remote users
- proxy-scoped bearer token validation
- raw upstream relay to ClickHouse, Prometheus, Loki, and Ethereum nodes
- rate limiting and audit logging

`proxy` must not own user-facing operation semantics.

### `panda`

`panda` is a thin client over the server API:

- config lookup
- local auth bootstrap UX (`panda auth ...`)
- output formatting
- no local module bootstrapping
- no direct datasource or proxy logic

## Deployment Modes

Three deployment modes are supported.

### 1. All local

```text
panda -> local server -> local proxy -> upstreams
```

- intended for trusted local operation
- no hosted auth requirement

### 2. Local server + hosted proxy

```text
panda -> local server -> hosted proxy -> upstreams
```

- the server still runs on the user's machine
- hosted proxy keeps credentials remote
- `panda auth login` bootstraps access to the hosted proxy

### 3. Hosted panda for agents

```text
agent (MCP or HTTP) -> hosted server -> proxy -> upstreams
person (browser)    -> hosted server web app
```

- the server runs as a shared service with a `hosted:` config block
- it is an OAuth 2.1 authorization server for agents; people sign in through
  an upstream OIDC identity provider and approve each agent on a consent page
- every agent request is authenticated by the agent's access token, and the
  server calls the proxy with the person's own upstream token plus a short
  delegation assertion carrying the agent's grant and scopes
- the proxy authorizes with the person's grants capped by the delegated
  scopes, so an agent never exceeds what the person may do or allowed
- MCP exposes `search` and `query`, plus `trigger` for connections allowed to
  start workflows; the same operations are on `/api/v1`
- `pkg/hosted` owns sign-in, grants and tokens; `web/` is the web app

## Module Model

Integrations are called modules and live under `modules/` (plus the content-only `datasets/` module at the repo root).

Base contract:

- `Name`
- `Init`
- `ApplyDefaults`
- `Validate`
- `Start`
- `Stop`

Optional capabilities are declared explicitly in `pkg/module/module.go`, for example:

- datasource metadata
- examples
- custom resources
- proxy-aware startup
- proxy-discoverable
- cartographoor-aware startup

Modules are server-side integrations. They expose behavior through server operations, CLI commands, examples, resources, and search; they do not define new MCP tools.

### Datasource Discovery

Datasource identity (name, description, metadata) is owned by whichever proxy advertised it.
The server builds a proxy router from every configured `proxies:` entry and, when enabled, an embedded loopback `local_proxy` route.
Queries are routed to the proxy that owns the requested datasource.
Modules that implement `ProxyDiscoverable` initialize from discovered datasources.
The proxy client refreshes datasource info every 60 seconds by default (the embedded local proxy polls every 5 seconds).

## Guardrails

- do not add new MCP tools for modules
- do not move product semantics back into `proxy`
- do not make `panda` reconstruct server state locally
- datasource identity belongs to the proxy route that advertised it; modules must not define their own datasource config
