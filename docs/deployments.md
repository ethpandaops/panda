# Deployments

See [architecture.md](architecture.md) for the source-of-truth responsibility split.

This repo has one intended product topology:

```text
panda -> server -> proxy/proxies -> datasources
```

- `panda` is a client.
- `server` owns MCP, the HTTP API, and search.
- `proxy` routes own datasource credentials.

## Components

- `panda`: local CLI that talks to `server` over HTTP.
- `server`: runs MCP transports, the CLI-facing HTTP API, and search.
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

Use this when users should run the server locally but access your hosted credential proxy.

```text
panda -> local server
local server -> hosted proxy
hosted proxy -> datasources
```

- the user runs `server` locally
- the user points `panda` at that local server
- the local server points a `proxies:` entry at the hosted proxy

This is the recommended external-user shape when you do not want to run servers for your users.

## Configuration Split

- `panda` config:
  - `server.url` or `server.base_url`
- `server` config:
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

- each datasource (`clickhouse`, `prometheus`, `loki`, `benchmarkoor`), or
  each of its `variants`, needs its own `allowed_orgs`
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
entity ServiceAccount in [Group] { username: String };
entity Datasource { kind: String, name: String, variant?: String };
entity Feature;
entity Workflow { repository: String, workflow: String };

action query appliesTo { principal: [User, ServiceAccount], resource: [Datasource], context: {} };
action use appliesTo { principal: [User, ServiceAccount], resource: [Feature], context: {} };
action dispatch appliesTo { principal: [User, ServiceAccount], resource: [Workflow], context: {} };
action read appliesTo { principal: [User, ServiceAccount], resource: [Workflow], context: {} };
```

- The principal is the identity the token's issuer asserts. An issuer with
  `principal_claims` set (see below) asserts it in the `principal_type`
  (`user` or `service`) and `principal_id` claims, giving
  `User::"<principal_id>"` or `ServiceAccount::"<principal_id>"`. Otherwise
  the principal is `User::"<issuer>#<subject>"`. In auth mode `oauth` the
  proxy is the issuer and asserts `User::"github:<GitHub user id>"`. Either
  principal is `in` a `Group` for every entry of the token's `groups`.
- Datasources are `Datasource::"<kind>/<name>"`; a datasource with `variants`
  has one resource per variant, `Datasource::"<kind>/<name>#<variant name>"`,
  and the first variant the caller is permitted wins. Name every variant a
  policy refers to: an unnamed variant falls back to its index, which changes
  when the list is reordered. `ethnode`, `faucet`, `github` and `uploads` are
  `Feature::"<name>"`; each `github.workflows` entry is `Workflow::"<id>"`.
- A policy's `@id` annotation names it in audit entries; ids starting with
  `allowed_orgs:` are reserved.
- A `forbid` that fails to evaluate denies the request.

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

### Issuer-asserted identities

Policies that name a person or service account need an identity that cannot
be renamed or reassigned. Have the issuer assert one, and trust it per issuer:

```yaml
auth:
  issuers:
    - issuer_url: "https://idp.example.com"
      client_id: "panda-proxy"
      principal_claims: required   # or optional, while clients migrate
```

With `required`, a token without a valid `principal_type` and `principal_id`
is rejected. With `optional`, such a token falls back to its subject, so
existing sessions keep working until their tokens carry the claims. Only set
it for issuers whose `principal_id` values are stable and not user-editable;
issuers that set it share one identity namespace.

### Workflow dispatch

`github.workflows` lists the only workflows `panda workflow` can dispatch (see
`proxy-config.example.yaml`). Each entry pins the repository, workflow file
and ref, and declares the inputs a caller may pass; anything undeclared is
rejected before GitHub is called. No `allowed_orgs` applies: a workflow is
unreachable until a policy permits `dispatch` on it. A `workflow` may name
one declared `enum` or `pattern` input as `{input}` (for example
`build-push-{client}.yml`): that input picks the file and is not passed to
the workflow, and run status accepts only runs of files it could pick. `read` allows checking
the status of any run of the workflow, not only the caller's. A value checked
against a `schema` is dispatched as compact JSON (valid YAML) of what was
validated, not the caller's original text.

```yaml
authorization:
  policies: |
    @id("integration-tests")
    permit (
      principal == User::"github:1234567",
      action in [Action::"dispatch", Action::"read"],
      resource == Workflow::"integration-tests"
    );
```

With `auth.mode: none` (all-local mode) there is no user and neither
`allowed_orgs` nor `authorization.policies` is enforced.

### Agent delegation

Hosted panda calls the proxy as the person an agent works for. Give its
upstream client a `delegation` block: tokens for that client are accepted only
together with a delegation assertion signed by hosted panda, and the
assertion's scopes cap every decision for the request.

```yaml
auth:
  issuers:
    - issuer_url: "https://idp.example.com"
      client_id: "panda-hosted"
      principal_claims: required
      delegation:
        issuer: "https://panda.example.com"
        jwks_url: "https://panda.example.com/keys"
        audience: "panda-proxy"
```

`panda:read` covers `query`, workflow `read` and the `ethnode` feature;
`panda:trigger` covers `dispatch` and the other features. Policies can use
`context.delegated` and `context.scopes`, for example to keep agents off a
datasource variant. Policy ids starting with `panda:` are reserved.

## Hosted Panda for Agents

Run `panda-server` with a `hosted:` block to serve agents and the web app:

```yaml
proxies:
  - name: hosted
    url: "https://proxy.example.com"
    auth:
      mode: client_credentials   # a service account used only for discovery
      issuer_url: "https://idp.example.com"
      client_id: "panda-discovery"
      username: "panda-discovery"
      password: "${PANDA_DISCOVERY_PASSWORD}"

hosted:
  base_url: "https://panda.example.com"
  database_url: "${HOSTED_DATABASE_URL}"        # Postgres
  signing_key_file: /etc/panda/signing.pem      # P-256, also signs delegation assertions
  encryption_key: "${HOSTED_ENCRYPTION_KEY}"    # 32 bytes, base64
  upstream:
    issuer_url: "https://idp.example.com"
    client_id: "panda-hosted"
    client_secret: "${HOSTED_CLIENT_SECRET}"    # redirect URI: <base_url>/auth/callback
  admins:
    groups: ["example-org:admins"]
  # idle_expiry: 2160h                # connections end after 90 idle days
  # upstream_refresh_interval: 15m    # how fast a revoked upstream session stops agents
```

- Agents add `<base_url>/mcp`, or follow `<base_url>/connect.md` for the
  device login and the HTTP API.
- Agents register with a Client ID Metadata Document, dynamic registration, or
  the built-in `panda-agent` device client. Metadata documents and their keys
  are fetched only from public https addresses.
- People choose each agent's permissions; agents cannot ask for them. Agent
  access tokens are opaque and checked against the grant on every call, so a
  revoke takes effect immediately. Refresh tokens rotate, and reusing one
  revokes the connection.
- The web app is embedded from `web/dist`; build it with `make build-web`
  before building the server.

## Notes

- there is no client-side `proxy.mode`
- `panda` does not embed the proxy
- if the server is not running, `panda` cannot query anything
