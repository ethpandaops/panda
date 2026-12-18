# Repository Guide

This file provides guidance to coding agents working in this repository.

## Project Overview

ethpandaops/panda is a server + proxy system for Ethereum analytics. The server is the only product API boundary for `panda` and MCP clients, and delegates credentialed upstream access to a separate proxy.

The architecture is:
- `panda` talks to `server`
- `server` routes through `proxy`/`proxies`
- each `proxy` talks to the datasources it advertises

Modules provide integration-specific metadata and behavior for ClickHouse, Prometheus, Dora, Forky, Ethnode, EVM, CBT, Benchmarkoor, Tracoor, and block archive.

See `docs/architecture.md` for the canonical boundary definition.

## Architectural Guardrails

- `server` is the product API boundary for `panda` and MCP clients
- `proxy` is a thin credentialed upstream gateway, not a product operations API
- module behavior is exposed through server operations, CLI commands, examples, resources, and search; agents reach it through the operation catalog, never through new MCP tools
- datasource identity is owned by the proxy route that advertised it; the server has no datasource view of its own and reads every datasource as the caller of the request
- rendered content (resources, examples, getting-started, error hints) is written in CLI voice: it tells the reader which `panda` command to run

## Supported Deployment Modes

Three deployment modes are supported:

1. all local: `panda -> local server -> local proxy`
2. local server + hosted proxy: `panda -> local server -> hosted proxy`
3. hosted panda for agents: `agent -> hosted server -> proxy` (see `docs/architecture.md`)

## Testing

Test behavior through public interfaces, including upstream contracts. Keep structural gates for invariants such as binding each operation exactly once or parsing every documented `panda` command. Assert independently expected results and observable effects, including missing or duplicate effects. A broken result should fail the check; a private refactor should leave it green. Avoid assertions on helper calls, mock wiring or fixtures themselves.

Delete tests that pin a past incident, workaround or wording. Keep broad contracts and even narrow security boundaries. Check external effects at the destination, pair rejection with a valid control, and assert error types or status codes instead of prose.

For each new test, show it failing for the intended reason before the fix or against a deliberately broken local copy, then passing on the correct behavior. Never weaken assertions to pass. If reproduction is impractical, report why and what you verified instead.

## Comments

Keep only license or legal headers, non-obvious constraints imposed by external dependencies, platforms, vendors or protocols, pragmas, public API contract docs, and issue or RFC links explaining constraints the code cannot express. Suppress lint only for faulty or pedantic rules.

Make surprises in our own code clear through names, types or structure. Delete narration, history, TODOs, “do not remove” notes and commented-out code. Review the diff for stray comments before finishing.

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

# Generate
make generate                 # Devnet service commands and operations from specs/ (CI checks they are current)
make sync-specs               # Download the upstream specs pinned in specs/services.yaml, then generate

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

1. `panda` calls `server` operations over the product HTTP API; MCP clients call `search`, `query` and `trigger` on `/mcp`, which run the same server operations
2. `server` runs the operation through the owning module
3. `server` routes through the proxy client/router for credentialed upstream access to ClickHouse, Prometheus, Ethnode, Benchmarkoor, and devnet services (spamoor, assertoor, upgradoor, relayed as the caller)

### Module System

Twelve compiled-in modules are registered in `pkg/app/app.go`:
- `clickhouse`
- `prometheus`
- `dora`
- `forky`
- `ethnode`
- `cbt`
- `benchmarkoor`
- `tracoor`
- `block_archive`
- `evm`
- `devnet` (examples for the spamoor/assertoor/upgradoor relay, and the service operations generated from `specs/`; the server runs them in `pkg/server/operations_devnet.go`)
- `datasets` (dataset knowledge packs, lives in `datasets/` at the repo root)

Each module implements `module.Module` in `pkg/module/module.go`. Optional capability interfaces live alongside it in `pkg/module/module.go`.
- `CallerAware` — receives `module.Caller`, which lists the caller's datasources and runs ClickHouse queries as the caller
- `CartographoorAware` — receives network discovery client
- provider interfaces such as examples and resources are optional and capability-based

Every compiled-in module is initialized. Datasource identity is owned by the proxy that advertised it. The server asks each proxy's `GET /datasources` as the caller of a request, caches the answer per caller for 15 seconds, and routes each datasource request to the proxy that lists it for that caller; a datasource more than one proxy lists is unavailable.

### Server Startup Order

Before startup, the composition root (`cmd/server/cmd/listeners.go`) decides the listeners: one trusted listener without `hosted:`; with it, a public listener authenticated by `pkg/hosted`, plus a trusted one on a loopback `server.operator_address` if set. It refuses a hosted config that leaves `local_proxy.enabled` unset or true, or gives `proxies[0]` no `delegation_audience`.

1. Module registry (register all compiled-in modules, no init yet)
2. Proxy client/router (reachability and embedding discovery with the server's own credentials, refreshed every 60s by default; embedded local proxy every 5s)
3. Module initialization (every compiled-in module) and start
4. Cartographoor client
5. Semantic search runtime
6. `module.Caller` wired into `CallerAware` modules, then the MCP resource registry
7. Product HTTP API and the agent MCP surface (`search`, `query`, `trigger`)

### Public Surfaces

MCP tools are exactly these three in every mode, with the same names, schemas, annotations and server instructions, built by one function (`newAgentMCPServer` in `pkg/server/agent.go`):
- `search` — catalog operations with their arguments, plus examples, runbooks, EIPs and consensus specs; optional `type`, `category`, `dataset`, `tag`, `status`, `fork` and `limit` narrow the knowledge results
- `query` — run a read operation from the catalog
- `trigger` — run an operation with side effects, such as starting a workflow

Do not add MCP tools. A new operation is an exported `Definition` in `pkg/operations/operations.go` with its effect (`Read`, or `Trigger` when it has side effects), the resource a hosted connection needs (a datasource type, Ethereum nodes, a workflow, or a feature such as `faucet` or `uploads`), `Agent` when agents may use it and `Operator` when only the person running the server may; the server binds it exactly once in its module's bindings (`pkg/server/operations_*.go`), and the registry refuses to start on a missing, duplicate or orphan binding. An agent capability is also an entry in `pkg/server/catalog.go`; agents find it with `search` and run it with `query` or `trigger`.

Every operation is a typed `Operation[A, R]`, and `Bind` refuses one whose arguments are not a struct. It takes its arguments from the tags of `A` (`json`, `required`, `description`, `enum`, `pattern`, `passthrough`, `expression`), which search, validation and `typedEntry` all read. Its executor is `func(ctx, A) (R, error)` and never writes an HTTP response: the transports encode `R` (HTTP returns JSON or passes `Media` through; MCP returns the same JSON, text `Media` as text, refuses binary, and pages whole items, lines or the largest member of a result over 60 KB, never cutting a value, and answers a trigger that ran but cannot show its result with a success that says so; the CLI's `--json` prints the result as JSON). Only `Media` carries raw bytes, and the registry refuses a typed operation with a free-form argument at any depth (one whose name ends, in any case, in `sql`, `query`, `path`, `url`, `uri`, `endpoint`, `method`, `accept` or `format`, such as `api_path`, or that is tagged `passthrough`) unless it returns `Media`, narrows the argument with an enum, or tags it with an `expression` language whose every answer `R` describes on an operation that reads that language's datasource (only `promql`, on operations that need a `prometheus` datasource). It also refuses an `R` that holds any answer (`any`, `json.RawMessage`, `[]byte`, or a list or map of them); such an operation returns `Media`. An executor decodes upstream JSON with `operations.DecodeResult`, which refuses `null`, a missing field tagged `required:"true"` and an answer of another shape; fields an upstream always sends are required values, others are pointers. A trigger has already run when its answer arrives, so it decodes with `operations.DecodeTriggerResult`: an answer that does not fit `R` but still decodes into it as plain JSON is a success, with a note saying so in `X-Panda-Note` on HTTP, a second text on MCP and stderr in the CLI, and only an answer that does not even decode plainly fails. Each typed operation has a contract test that decodes a recorded upstream answer (`testdata/contracts`). The CLI builds its operation commands at runtime from the catalog the server publishes at `GET /api/v2/catalog` (`pkg/catalog` is the format, `pkg/commands` holds each operation's command path, positional arguments, flags and render hint). The catalog lists only the operations the caller is offered, the same ones `search` offers, with arguments narrowed to the caller's grant; it has its own format version (`catalog.Format`, refused by a CLI of another major) and an ETag, and the CLI caches it per server under its config directory and revalidates it before running a catalog command, while `--help` and completion read a cache checked within the last five minutes and ask the server when the cache is older or lacks the command; signing in to or out of hosted panda drops the cache. Every operation has a catalog command or a `Skip` with a reason (`TestEveryOperationHasACompleteCatalogEntry`); a skipped operation runs through a compiled recipe or `panda query`/`panda trigger`. Render hints are data: a template over a fixed set of formatters, a table, JSON or raw `Media`. Templates and tables print without control characters and share one 10-second, 64 MiB budget per answer; other answers lose their control characters when printed to a terminal and keep their bytes when piped; a catalog can change only what a command sends to the server that published it and how the answer prints. Compiled commands stay for what a catalog cannot describe: local commands (`auth`, `kube`, `ssh`, `init`, `server`, `upgrade`, `config`, `version`) and recipes that read or write files, call several operations or follow one (`upload`, `evm faucet`, `workflow run`, `block-archive download`, `ethnode version`, `schema`, `datasets`, `read`, `getting-started`). Each recipe names the operations it needs with `recipe` and fails with an upgrade message, before calling anything, when the catalog lacks one; `alsoCalls` names operations it may also call, which the coverage gates count and which are checked only where the recipe needs them (`workflow run --wait` checks `workflows.run_status` before dispatching). A catalog command never replaces a compiled command or its flags; it adds commands only under an unused name or under the compiled groups made to hold them (`ethnode`, `evm`, `workflow`, `block-archive`), whose help stays compiled. Commands the CLI cannot read are left out and counted, and an unknown command then suggests `panda upgrade`. `TestEveryOperationHasACommandOrASkip` and `TestEveryCommandRunsTheOperationsItCovers` in `pkg/cli` run against the catalog-built tree, and the contract tests that execute an operation, plus the spec, link and network tests that call `renderRecorded`, print each recorded answer through every hint of its operation and compare the human output with `pkg/server/testdata/rendered` (devnet service operations: `pkg/commands/testdata/rendered`; regenerate with `go test -update-rendered`). A full `pkg/server` run fails when an operation that prints through a template or table has no rendered answer. Recipes read the server's answer with `operations.DecodeResult`, so a recipe and server that disagree on a result's shape fail with an error naming the operation instead of printing empty values. `TestEveryDocumentedCommandParses` checks that every `panda ...` command in the README, `docs/`, runbooks, dataset guides and examples, module examples, the skills in `.claude/skills` and `pkg/server/skills`, `specs/README.md`, `tests/eval/README.md`, the getting-started guide and help text names a real command whose flags exist and take the values given and whose arguments fit; a `<placeholder>` or `$variable` counts as a value. Arguments must match an argument's name exactly; any other key is refused with 400. `/api/v2/operations/{id}` runs a `Trigger` only on POST. `/api/v1/operations/{id}` and the routes the CLI called before operations were typed (`/api/v1/datasources`, `/api/v1/resources`, `/api/v1/resources/read`, `/api/v1/workflows`, `/api/v1/workflows/dispatch`, `/api/v1/workflows/run-status`, `POST /api/v1/uploads`) answer 426 telling the client to run `panda upgrade` on the trusted listener, where only the `panda` CLI calls them, so an older CLI fails loudly instead of printing empty values. The CLI sends `User-Agent: panda/<version> (<os>/<arch>)` (`version.UserAgent`) on every request to the server; the server logs it, and hosted usage records keep it in the call event's `detail`, but nothing branches on it. Devnet service operations (`spamoor.*`, `assertoor.*`, `upgradoor.*`) are generated from the API specs in `specs/` (see `specs/README.md`), not written by hand; each is typed, with the effect and grant `specs/services.yaml` declares for it, and its contract test replays a recorded answer from `modules/devnet/testdata/recorded`. Deleting published uploads stays in the `panda` CLI, where it is confirmed interactively.

Who a request acts for depends on the listener it arrives on, never on a mode check. `internal/boundary` fails if non-test code in `pkg/server`, `pkg/app` or `pkg/config` imports `pkg/hosted`, names hosted in an identifier or a string, reads the `hosted:` section through a field not named `Hosted`, refers to `OperatorAddress`, or reads which listeners run outside `pkg/server/listeners.go`; `scripts/lint-structure.sh` fails if those packages depend on `pkg/hosted` at all, or if a package other than `pkg/server`, `pkg/hosted` and `cmd/...` imports `pkg/grant`. Both checks read syntax and imports, so they catch these forms of a mode check, not every branch that could stand in for one. Authenticators put a `grant.Connection` or a signed-in person on the context (`pkg/grant`), and one route table (`pkg/server/routes.go`) names the credential each route takes; each listener mounts only the routes whose credential it accepts.
- trusted listener (local, or a hosted server's `server.operator_address`): the person running the server. Read and trigger are allowed, `trigger` is always listed, nothing is recorded, and operations run with the server's own proxy credentials.
- public listener (`hosted:` config): the agent's connection. Operations run as the person, capped by the permissions the person granted the connection (all data or chosen datasources, workflows, and the `ethnode`, `faucet` and `uploads` features); `search` offers only operations the connection can use, calls outside them fail with 403 before reaching the proxy, and `trigger` is listed only for connections with a workflow, `faucet` or `uploads`; every call is recorded on the connection; requests without a connection fail. The same operations are on `/api/v2/search`, `/api/v2/catalog` and `/api/v2/operations/{id}`; `/api/v1/search` and `/api/v1/operations/{id}` stay as aliases with the same results, checks and usage records, for agents that kept older instructions.

Every listener serves MCP resources from one MCP server. `resources/list` and `resources/templates/list` show only what the caller's `resources.list` returns, and `resources/read` runs `resources.read`, through the same executor, grant checks and usage records as the `query` tool, so a connection without ClickHouse sees no schema templates and cannot read a schema of a datasource it was not granted. Skill resources (`skill://`) are listed for everyone.

Module behavior is exposed through server operations, CLI commands, examples, resources, and search, and rendered content tells the reader which `panda` command to run. There are no per-module MCP tools.

CLI commands and groups include:
- `assertoor`, `spamoor`, `upgradoor` (`panda <service> <network> <command>`, generated from `specs/`)
- `auth` (`auth login` signs the server in to the proxy, then signs in at the issuers of the clusters and SSH hosts in the access list, so `kube token` and `ssh cert` need no browser; it writes no kubeconfig or ssh config. With `server.auth.mode: hosted`, `auth login`, `logout` and `status` manage panda's own device sign-in to hosted panda as a person-approved connection instead, and panda then calls only `/api/v2/operations`, `/api/v2/search` and `/api/v2/catalog` with that bearer; see `docs/deployments.md`)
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
- `kube` (Kubernetes credentials: `kube setup`, alias `kube login`, signs in once per issuer unless `auth login` already did and writes kubeconfig entries for the clusters in the access list, which the proxy serves at `GET /infrastructure` and the `access` config section overrides; `kube token` is kubectl's exec credential plugin and exchanges a session token, or a device-flow login, for a cluster token; see `docs/kube.md`)
- `kubectl` (runs the kubectl on `PATH` when it is 1.31 or newer, else downloads a pinned, SHA-256-checked kubectl into the cache; see `docs/kube.md`)
- `networks`
- `prometheus`
- `query`, `trigger` (`panda query <operation> '<args as JSON>'` runs any read operation and `panda trigger` any trigger, as the MCP tools do)
- `read`
- `resources`
- `schema`
- `search` (`search operations` searches operations as the MCP `search` tool does; `search <query>` includes them)
- `server`
- `specs` (consensus spec constants and documents)
- `ssh` (SSH certificates: `ssh HOST.DOMAIN` gets a short-lived certificate for that host from the step-ca SSH CA in the access list and connects through its pinned jump host with panda's own SSH client (`golang.org/x/crypto/ssh`), so it needs no OpenSSH; `ssh cert` only gets the certificate; `ssh setup` writes an ssh config so plain ssh does the same; see `docs/ssh.md`)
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
- `./config.yaml`, except that the CLI refuses an `access` section found this way

`panda init` creates `~/.config/panda/config.yaml` with `server.url`.

Key config sections (`access`, for `panda kube setup` and `panda ssh`, is described in `docs/kube.md` and `docs/ssh.md`):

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
  catalog/         # Command catalog format, argument validation and render hints
  cli/             # CLI command definitions
  commands/        # The server's command presentations: paths, flags and render hints per operation
  module/          # Module interface and registry
  server/          # Server builder, HTTP API, MCP transport
  proxy/           # Proxy client/server, auth, handlers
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
  dora/            # Dora module
  forky/           # Forky module
  ethnode/         # Ethnode module
  evm/             # EVM module (faucet, wallets)
  cbt/             # CBT module
  benchmarkoor/    # Benchmarkoor module
  tracoor/         # Tracoor module
  block_archive/   # Block archive module
  devnet/          # Devnet relay examples and generated service operations (gen/ is the generator)
specs/             # Devnet service OpenAPI specs that make generate reads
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
