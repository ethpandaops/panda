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
- MCP clients get the same three tools in every mode: `search`, `query` and `trigger`, over one catalog of server operations.

## Responsibilities

### `server`

`server` owns all product behavior:

- MCP transports and HTTP API
- the agent MCP surface: `search`, `query` and `trigger` over the operation catalog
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
- raw upstream relay to ClickHouse, Prometheus, and Ethereum nodes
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
  delegation assertion carrying the agent's grant and the permissions the
  person chose for it: all data or specific datasources, workflows, and the
  `ethnode`, `faucet` and `uploads` features
- the person can only grant what the proxy's `GET /access` says they may use,
  and the proxy authorizes with the person's grants capped by the delegated
  permissions, so an agent never exceeds what the person may do or allowed
- MCP exposes the same `search`, `query` and `trigger` tools as a local server;
  `search` offers only operations the connection can use, `trigger` is listed
  only for connections with a workflow, `faucet` or `uploads`, and the same
  operations are on `/api/v1`
- `pkg/hosted` owns sign-in, grants and tokens and mounts its own routes;
  `web/` is the web app

## Listeners and Authority

`cmd/server/cmd` is the composition root. It decides which listeners run and
what each accepts, and injects them into `pkg/server`:

- the trusted listener answers the operator without credentials. A server
  without `hosted:` runs one on `server.host`, which defaults to `127.0.0.1`
  natively; binding anywhere else takes `server.host` or the images'
  `PANDA_SERVER_DEFAULT_HOST`. It refuses cross-site requests and unknown
  `Host` names. A hosted server may add one on a loopback
  `server.operator_address`.
- the public listener, run with `hosted:`, accepts a connection's bearer
  token, a signed-in person's session or a one-time upload link, each through
  the `server.Identity` the composition root injects. `pkg/hosted` implements
  it and mounts its own OAuth, sign-in and web app routes.

One route table in `pkg/server/routes.go` lists every route with the
credential it takes, and each listener mounts only the routes whose
credential it accepts, so an operator route never answers on the public
listener. Authenticators put a `grant.Connection` or a signed-in person on
the request context (`pkg/grant`); the server turns it into the request's
authority, and everything below, from operations and their grant checks to
uploads, the faucet and proxy calls, reads that authority. `internal/boundary` fails the build if non-test code in `pkg/server`, `pkg/app` or `pkg/config` imports `pkg/hosted`, names hosted in an identifier or a string, reads the `hosted:` section through a field not named `Hosted`, refers to `OperatorAddress`, or reads which listeners run outside `pkg/server/listeners.go`; `scripts/lint-structure.sh` fails if those packages depend on `pkg/hosted` at all, or if a package other than `pkg/server`, `pkg/hosted` and `cmd/...` imports `pkg/grant`. Both checks read syntax and imports, so they catch these forms of a mode check, not every branch that could stand in for one.

## Agent MCP Surface

Every server, local or hosted, exposes the same MCP tools with the same schemas and instructions, built by one function (`pkg/server/agent.go`) over one operation catalog (`pkg/server/catalog.go`), which lists the registry's agent operations with their arguments:

- `search` finds catalog operations as id and summary, plus examples, runbooks, EIPs and consensus specs; searching operation ids returns their full arguments, and an empty query lists every operation the caller may use
- `query` runs a read operation
- `trigger` runs an operation with side effects, such as starting a workflow, claiming from a faucet or preparing an upload

Who an agent acts for depends on the listener its request arrives on. On the trusted listener it is the person running the server: everything is allowed, `trigger` is always listed, and operations use the server's own proxy credentials. On the public listener it is the agent's connection: operations run as the person within the connection's permissions, each call is recorded on the connection, and a request without a connection is refused. Each operation's definition in `pkg/operations` names its effect and the resource it needs: a datasource (from its `datasource` argument), Ethereum nodes, a workflow (from its `workflow` argument), or a feature such as `faucet` or `uploads`. Every surface runs operations through one registry, which binds each definition exactly once. Every operation is typed: its executor returns a value the transports encode, and the CLI reads that value strictly, so a CLI and server that disagree on its shape fail with an error naming the operation. On `/api/v2/operations/{id}`, an operation whose effect is `Trigger` runs only for POST; any other method gets 405 with `Allow: POST` before the operation runs. On the trusted listener `/api/v1/operations/{id}` and the routes older CLIs called answer 426 asking for `panda upgrade`; on the hosted listener `/api/v1/operations/{id}` and `/api/v1/search` are aliases of their v2 routes, so agents with older instructions keep working. The server checks it to filter `search` and to refuse calls early with a clear message; the proxy is still the enforcement point. Every server serves MCP resources: listing them runs `resources.list` and reading one runs `resources.read` as the caller, so a connection lists and reads only what its grant covers, and each list and read is recorded on it.

Uploads from agents keep the CLI's private preview: `uploads.create` returns a preview link, and nothing is published until the person opens it and clicks "Make public" (hosted, signed in, through the connection that prepared it). Small files go inline in the call. For a file on the agent's disk, `uploads.create` without `content` returns a one-time `upload_url` that takes one HTTP PUT of up to 100 MB within 15 minutes and answers with the preview link; hosted, it is bound to the connection, which must still be active and have `uploads` when the file arrives. Deleting published uploads stays in the `panda` CLI, where it is confirmed interactively.

## CLI Commands From the Server

The server publishes its command catalog at `GET /api/v2/catalog` on both listeners. Each entry is an operation the caller may use, the same ones `search` offers, with its summary, effect, argument schema narrowed to the caller's grant, and the CLI commands that run it: the command path and aliases, positional arguments, flags, and a render hint. The catalog has its own format version and an ETag; `panda` caches it per server under its config directory, revalidates it before running a catalog command, reads a cache checked within the last five minutes for `--help` and completion (asking the server when the cache is older or lacks the command, and falling back to the cache when the server cannot answer), and refuses a catalog of another format major, asking for `panda upgrade`. A server without the route is older than the CLI, and `panda` asks for a server upgrade. A new operation on the server becomes a command without a CLI release.

A catalog is data, so a server can change only what a command sends to that same server and how the answer prints. `panda` validates arguments against the fetched schema before sending them, sends each operation only to `/api/v2/operations/<id>` on the server that published the catalog, and never lets a catalog write files, open a browser, run a process, read local files, or replace a compiled command. A catalog can add a command under any name no compiled command uses, so what someone types there goes to that server. A render hint is indented JSON, raw `Media`, a table, or a template over a fixed set of formatters, with one 10-second, 64 MiB budget per answer. Templates, tables, help texts and errors print without control characters, and every other answer loses them when printed to a terminal, so a server cannot move the cursor, set the clipboard or reorder text there; piped output keeps the answer's bytes.

Commands a catalog cannot describe stay compiled: local commands such as `auth`, `kube`, `ssh`, `init`, `server`, `upgrade` and `config`, and recipes that read or write files, call several operations or follow one, such as `upload`, `evm faucet`, `workflow run` and `ethnode version`. Each recipe names the operations it calls and asks for a server upgrade when the catalog lacks one.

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

- examples
- custom resources
- acting for the caller (`CallerAware`)
- cartographoor-aware startup

Modules are server-side integrations. They expose behavior through server operations, CLI commands, examples, resources, and search; they do not define new MCP tools. To give agents a module capability, add the server operation to the operation catalog.

### Datasource Discovery

Datasource identity (name, description, metadata) is owned by whichever proxy advertised it.
The server builds a proxy router from every configured `proxies:` entry and, when enabled, an embedded loopback `local_proxy` route.

The server has no datasource view of its own. What exists is what the caller of a request can see: locally the person whose login the server uses, and in hosted mode the person behind the agent. For each caller the server asks every proxy's `GET /datasources` as that caller and caches the answer for 15 seconds. Queries go to the proxy that lists the datasource for that caller (a datasource more than one proxy lists is unavailable), and modules read datasources and run schema queries through `module.Caller`.

The server's own proxy credentials are used only to check that each proxy is reachable and to embed the search corpus; they need no access to any data.

## Guardrails

- do not add MCP tools; agent capabilities are entries in the operation catalog
- do not move product semantics back into `proxy`
- do not make `panda` reconstruct server state locally
- datasource identity belongs to the proxy route that advertised it; modules must not define their own datasource config
