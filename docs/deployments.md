# Deployments

See [architecture.md](architecture.md) for the source-of-truth responsibility split.

This repo has one intended product topology:

```text
panda -> server -> proxy/proxies -> datasources
```

- `panda` is a client.
- `server` owns MCP, HTTP API, sandbox execution, sessions, and search.
- `proxy` routes own datasource credentials.
- sandboxed Python talks to the local server using server-issued runtime tokens.

## Components

- `panda`: local CLI that talks to `server` over HTTP.
- `server`: runs MCP transports, the CLI-facing HTTP API, sandboxes, sessions, and search.
- `proxy`: credential boundary for ClickHouse, Prometheus, Loki, and ethnode. The server can route across multiple configured proxies plus its embedded local proxy.
- `modules`: datasource integrations, docs, resources, examples, and schema discovery.

## Local Docker Compose

Use this for repo development and normal local use.

```text
panda -> localhost:2480 (server container)
server -> http://ethpandaops-panda-proxy:18081
proxy -> datasources
```

- `docker compose up -d` runs `server` and `proxy`.
- `config.yaml` configures the server.
- `proxy-config.yaml` configures datasource credentials.
- `panda init` writes the client config with `server.url`.
- if the proxy is hosted and auth is enabled, run `panda auth login`

## Local Server + Hosted Proxy

Use this when users should execute code locally but access your hosted credential proxy.

```text
panda -> local server
local server -> hosted proxy
hosted proxy -> datasources
```

- the user runs `server` locally
- the user points `panda` at that local server
- the local server points a `proxies:` entry at the hosted proxy
- code still executes on the user’s machine

This is the recommended external-user shape when you do not want to execute code on your own servers.

## Configuration Split

- `panda` config:
  - `server.url` or `server.base_url`
- `server` config:
  - `server.sandbox_url`
  - sandbox settings
  - `proxies:` entries (`name`, `url`)
  - optional `proxies[].auth` (`mode`, `issuer_url`, `client_id`; for
    `mode: client_credentials` also `username` + `password` — service
    accounts mint tokens in memory, no seeded credential files)
  - optional `local_proxy` settings for the embedded loopback proxy
  - deprecated `proxy:` single-proxy form, promoted to `proxies[0]` when used alone
- `proxy` config:
  - optional hosted GitHub auth config
  - optional `github` workflow-dispatch credentials: `github.token`, or
    `github.app` (`app_id`, `installation_id`, and `private_key` or
    `private_key_file`) to authenticate as a GitHub App installation
  - datasource credentials
  - proxy auth/rate-limit/audit settings

## Proxy Access Control

With proxy auth enabled (`auth.mode: oauth` or `oidc`), the proxy authorizes
every request default-deny against `allowed_orgs`:

- each datasource (`clickhouse`, `prometheus`, `loki`, `benchmarkoor`,
  `compute`), or each of its `variants`, needs its own `allowed_orgs`
- the type-level features `ethnode`, `faucet`, `github` and `uploads` each need
  `allowed_orgs` too; `faucet.allowed_orgs` is required even when the faucet
  reuses the ethnode credential
- an empty or omitted `allowed_orgs` means no authenticated user can use it;
  the proxy logs a startup warning for each such entry
- `"*"` allows every authenticated user, including identities that carry no
  org group (for example CI service accounts or Dex tokens with only
  `org:team` groups); any other entry must exactly match one of the user's
  groups (`ethpandaops`, `ethpandaops:Core`, ...)
- requests for unknown datasource names or unrecognised routes are denied
- `/datasources` (filtered to what the caller may use) and the embedding routes
  are open to every authenticated user

### Authorization policies

Every decision is made by [Cedar](https://www.cedarpolicy.com/). Each
`allowed_orgs` entry becomes a `permit` policy, and `authorization.policies`
adds your own. A `forbid` overrides every `permit`, including those from
`allowed_orgs`. Policies are validated against the schema below at startup, so
an unknown entity type, action or attribute stops the proxy from starting.

```cedar
entity Group;
entity User in [Group] { username: String };
entity GitHubUser in [Group] { login: String };
entity Datasource { kind: String, name: String, variant?: Long };
entity Compute { name: String };
entity Feature;
entity Workflow { repository: String, workflow: String };

action query appliesTo { principal: [User, GitHubUser], resource: [Datasource], context: {} };
action use appliesTo { principal: [User, GitHubUser], resource: [Compute, Feature], context: {} };
action dispatch appliesTo { principal: [User, GitHubUser], resource: [Workflow], context: {} };
action read appliesTo { principal: [User, GitHubUser], resource: [Workflow], context: {} };
```

- The principal is `GitHubUser::"<numeric GitHub id>"` when the token carries
  a verified `github_id` claim (and `github_login`), and `User::"<subject>"`
  otherwise. Either is `in` a `Group` for every entry of the token's groups.
- Datasources are `Datasource::"<kind>/<name>"`; a datasource with `variants`
  has one resource per variant, `Datasource::"<kind>/<name>#<index>"`, and the
  first variant the caller is permitted wins. Compute backends are
  `Compute::"<name>"`; `ethnode`, `faucet`, `github` and `uploads` are
  `Feature::"<name>"`; each `github.workflows` entry is `Workflow::"<id>"`.
- A policy's `@id` annotation names it in audit entries; ids starting with
  `allowed_orgs:` are reserved.

```yaml
authorization:
  policies: |
    @id("core-everything")
    permit (principal in Group::"example-org:Core", action, resource);

    @id("members-only")
    forbid (principal, action, resource)
      unless { principal in Group::"example-access" };
```

With audit logging on, each entry records the decision as `authz_principal`,
`authz_action`, `authz_resource`, `authz_allowed` and `authz_policies` (the
policies that permitted the request, or the ones that forbade it).

### Workflow dispatch

`github.workflows` lists the only workflows `panda workflow` can dispatch (see
`proxy-config.example.yaml`). Each entry pins the repository, workflow file
and ref, and declares the inputs a caller may pass; anything undeclared is
rejected before GitHub is called. No `allowed_orgs` applies: a workflow is
unreachable until a policy permits `dispatch` (and `read`, for run status) on
it.

```yaml
authorization:
  policies: |
    @id("integration-tests")
    permit (
      principal == GitHubUser::"1234567",
      action in [Action::"dispatch", Action::"read"],
      resource == Workflow::"integration-tests"
    );
```

With `auth.mode: none` (all-local mode) there is no user and neither
`allowed_orgs` nor `authorization.policies` is enforced.

## Notes

- there is no client-side `proxy.mode`
- `panda` does not embed the proxy
- `panda` does not run sandboxes itself
- if the server is not running, `panda` cannot execute or query anything
