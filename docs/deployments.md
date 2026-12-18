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
- `proxy`: credential boundary for ClickHouse, Prometheus, ethnode, and the devnet service relay (spamoor, assertoor, upgradoor), which acts as the caller via IdP token exchange. The server can route across multiple configured proxies plus its embedded local proxy.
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
  - `server.host`, the address the server listens on. Without it the server
    listens on `127.0.0.1`. The Docker images set `PANDA_SERVER_DEFAULT_HOST=0.0.0.0`,
    which applies only when the config sets no `server.host`, so containers
    listen on all their interfaces unless the config says otherwise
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

- each datasource (`clickhouse`, `prometheus`, `benchmarkoor`), or each of
  its `variants`, needs its own `allowed_orgs`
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
- `/datasources` (filtered to what the caller may use), `/access` (see
  [Agent delegation](#agent-delegation)) and the embedding routes are open to
  every authenticated user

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

type RequestContext = {
  delegated: Bool,
  allData: Bool,
  datasources: Set<Datasource>,
  workflows: Set<Workflow>,
  features: Set<Feature>,
  nodeRead: Bool
};

action query appliesTo { principal: [User, ServiceAccount], resource: [Datasource], context: RequestContext };
action use appliesTo { principal: [User, ServiceAccount], resource: [Feature], context: RequestContext };
action dispatch appliesTo { principal: [User, ServiceAccount], resource: [Workflow], context: RequestContext };
action read appliesTo { principal: [User, ServiceAccount], resource: [Workflow], context: RequestContext };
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

Callers without the `github` feature may still use the `/github/actions`
route older clients call: a trigger is served as a dispatch of the workflow
with the same repository, ref and file (the `{input}` value read from the
file name), and a run status as a `read` of the workflow the run belongs to,
each authorized and validated exactly like `/workflows`.

With `auth.mode: none` (all-local mode) there is no user and neither
`allowed_orgs` nor `authorization.policies` is enforced.

### Agent delegation

Hosted panda calls the proxy as the person an agent works for. Give its
upstream client a `delegation` block: tokens for that client are accepted only
together with a delegation assertion signed by hosted panda, and the
permissions in the assertion cap every decision for the request.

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

The assertion's `perm` claim holds what the person granted the agent:

```json
{
  "all_data": false,
  "datasources": ["clickhouse/xatu", "prometheus/metrics"],
  "workflows": ["integration-tests"],
  "features": ["ethnode", "faucet", "uploads"]
}
```

A built-in `forbid` (`@id("panda:delegation")`) denies every delegated request
except:

- `query` on a datasource listed in `datasources` (`<kind>/<name>`, covering
  all of its variants), or on any datasource when `all_data` is true;
- `read` and `dispatch` on a workflow listed in `workflows`;
- `use` of `Feature::"ethnode"` for a read-only request when `all_data` is
  true or `features` contains `ethnode`;
- `use` of `Feature::"faucet"` or `Feature::"uploads"` when `features`
  contains it.

Nothing else, such as the `github` feature, can be delegated. Being a
`forbid`, it only narrows what the person's own policies permit: an agent never
gets access its person lacks. Entries that name no configured datasource,
workflow or feature grant nothing, and an assertion whose `perm` is malformed
is rejected. A node request is read-only (`context.nodeRead`) when it is a
beacon `GET` or `HEAD`, or an execution JSON-RPC call or batch of only read
methods (`eth_call`, `eth_getBlockByNumber`, `debug_traceTransaction`, ...;
not `eth_sendRawTransaction` or `admin_addPeer`).

Your own policies can refer to the delegation through the request context.
`context.delegated` is true for agent requests; `context.allData`,
`context.datasources` (`Datasource` entities, including the variants of each
granted datasource), `context.workflows` and `context.features` hold what was
granted, and are false or empty otherwise. For example, to keep agents off an
internal variant unless they were granted all data:

```cedar
@id("agents-public-only")
forbid (principal, action == Action::"query", resource == Datasource::"clickhouse/raw#internal")
when { context.delegated && !context.allData };
```

Policy ids starting with `panda:` are reserved. Audit entries of delegated
requests record `delegation_client`, `delegation_grant` and
`delegation_permissions`.

`GET /access` returns what the person behind the token could grant: the
datasources they may query, the workflows they may dispatch and the features
(`ethnode` for read-only node requests, `faucet`, `uploads`) they may use. It
is computed from the person's own policies, so a delegated caller gets the same
answer as its person, and it reads no data:

```json
{
  "datasources": [{"id": "clickhouse/xatu", "type": "clickhouse", "name": "xatu", "description": "..."}],
  "workflows": [{"id": "integration-tests", "name": "example-org/repo/tests.yaml", "description": "..."}],
  "features": ["ethnode", "faucet", "uploads"]
}
```

Each `issuer_url` and `client_id` pair may appear once. A token's `aud` must
name the client, and its `azp` or `client_id` claim, when present, must be
that client. A token whose audiences match clients configured differently
(for example one with `delegation` and one without) is rejected. Delegation
assertions must be issued no later than 30 seconds from now and live at most
five minutes.

## Hosted Panda for Agents

Run `panda-server` with a `hosted:` block to serve agents and the web app:

```yaml
proxies:
  - name: hosted
    url: "https://proxy.example.com"
    delegation_audience: "panda-proxy"   # this proxy's delegation.audience
    auth:
      mode: client_credentials   # hosted panda's own account; needs no data access
      issuer_url: "https://idp.example.com"
      client_id: "panda-server"
      username: "panda-server"
      password: "${PANDA_SERVER_PASSWORD}"

local_proxy:
  enabled: false   # required: agents reach data only through delegated proxies

server:
  host: 0.0.0.0
  port: 2480
  # operator_address: "127.0.0.1:2481"   # optional loopback listener for the operator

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

- `base_url` must be https; plain http is only accepted when the host is
  exactly `localhost`, `127.0.0.1` or `[::1]`.
- With `hosted:`, the listener on `server.host` and `server.port` is public:
  it accepts only connections' bearer tokens, signed-in people's sessions
  and one-time upload links, never the operator. `server.operator_address`
  adds a second listener for the operator, such as `panda` run on the host,
  with the same operations a local server has. It must be a loopback IP
  address, such as `127.0.0.1:2481` or `[::1]:2481` (not the name
  `localhost`), since it answers without credentials, and the server refuses
  to start otherwise. An upload link the operator makes works only on the
  operator's listener. Without `hosted:`, `server.operator_address` is a config error.
- Hosted panda revalidates each person's upstream identity every
  `upstream_refresh_interval`, so the identity provider must return an
  `id_token` on refresh or expose a userinfo endpoint. When it can't
  revalidate, that person's requests fail with 503.
- Public endpoints are rate limited per client IP, read from the connection's
  remote address. Behind a reverse proxy, set `client_ip` to read it from a
  header the proxy sets to exactly one address, on connections from the
  proxy's addresses only:

  ```yaml
  hosted:
    client_ip:
      header: X-Real-Ip
      trusted_proxies: ["10.0.0.0/8"]
  ```

  Without it, every client behind the proxy shares one limit.
- Agents add `<base_url>/mcp`, or follow `<base_url>/connect.md` for the
  device login and the HTTP API. The only scopes are `panda` and
  `offline_access`; agents get a refresh token only when they request
  `offline_access`, and other scopes are ignored.
- Agents register with a Client ID Metadata Document, dynamic registration, or
  the built-in `panda-agent` device client. Metadata documents and their keys
  are fetched only from public https addresses.
- People choose each agent's permissions on the consent page and can change
  them later on their connections page; agents cannot ask for them. A
  connection gets all data or chosen datasources, read-only Ethereum node
  access (`ethnode`), workflows it may start and follow, and the `faucet` and
  `uploads` features. Only what the proxy's `GET /access` says the person may
  use is stored. Agent access tokens are opaque and checked against the grant
  on every call, so a revoke or a change applies to the next call. Refresh
  tokens rotate, and reusing one revokes the connection.
- The MCP server publishes a `panda` skill through the MCP skills extension
  (`io.modelcontextprotocol/skills`): `skills/list`, `skills/get`, and
  `resources/read` of `skill://panda/SKILL.md`. The server instructions point
  to it too, and HTTP agents read it at `<base_url>/skills/panda/SKILL.md`.
- An agent's `search` lists only the operations its connection can use, with
  datasource and workflow arguments limited to what was granted; `trigger` is
  listed when the connection has a workflow, `faucet` or `uploads`. Calls
  outside the grant fail with 403 before they reach the proxy, which still
  enforces the grant.
- Faucet claims (`evm.faucet_start`, `evm.faucet_status`) and upload previews
  (`uploads.create`) run in the hosted server's memory, so a person's agent
  calls, upload links (`<base_url>/upload/<token>`) and preview links must
  reach the same replica, and the ingress must accept 100 MB request bodies
  on `/upload/`. An agent's upload stays
  private until its person opens the preview link at `<base_url>/u/<id>`,
  signed in, and publishes it; the publish runs through the agent's connection,
  which must still have `uploads`. Claims wait for their receipt with node
  reads, so a connection without `ethnode` or all data reports them
  unconfirmed.
- Hosted panda's own proxy account only checks each proxy is reachable and
  embeds the search corpus, so grant it no data. Everything an agent sees or
  runs is asked of the proxies as its person, and only of proxies that set
  `delegation_audience`: each gets the person's token with an assertion for
  its own audience, so give every proxy a distinct `delegation.audience`.
  The first proxy must set it; people's access is read from it. A datasource
  that more than one proxy lists is unavailable until only one does. A
  hosted config must turn the embedded local proxy off with
  `local_proxy.enabled: false`; leaving it unset or `true` alongside
  `hosted:` refuses to start.
- Agent request bodies are limited to 1 MiB. Proxy responses over 4 MiB fail
  with "result too large".
- The web app is embedded from `web/dist`; build it with `make build-web`
  before building the server.

### Use panda with hosted panda

People can point `panda` at hosted panda instead of a server they run. It
signs in as a connection, like any agent, with the permissions its person
chooses:

```yaml
# ~/.config/panda/config.yaml
server:
  url: "https://panda.example.com"   # hosted panda's base_url
  auth:
    mode: hosted
```

```bash
panda auth login     # device sign-in; approve it and choose this panda's permissions
panda auth status    # shows whether panda holds a sign-in for this server
panda search operations "block count"
panda auth logout    # revokes the connection and deletes the stored sign-in
```

- `panda auth login` runs the `panda-agent` device flow from
  `<base_url>/connect.md` with the scopes `panda` and `offline_access`,
  under the name "panda CLI". The person approves it on the consent page, signed in,
  and picks what this panda may do; it shows up on their connections page.
  panda refuses a sign-in page, token endpoint, device endpoint or
  revocation endpoint that is not on `server.url`'s scheme and host. It reads
  no access list, pins nothing and signs in at no other issuer.
- panda keeps the connection's tokens in
  `~/.config/panda/logins/<hash>.json` (mode 0600), the same store as its
  other device sign-ins, and refreshes them when needed. `panda auth logout`
  revokes the refresh token, which ends the connection, then deletes the
  file. When hosted panda refuses the token, panda says to run
  `panda auth login` again.
- panda sends the bearer only to `<base_url>/api/v2/operations/<id>`,
  `<base_url>/api/v2/search` and `<base_url>/api/v2/catalog`, and uses the one-time upload links that
  `uploads.create` returns. Everything else needs a server you run yourself,
  and panda refuses it without sending the request: the `/api/v1/auth/*`
  routes that sign a server in to a proxy, the access list that
  `panda kube setup` and `panda ssh` read (they use your own `access`
  config instead), `panda build` and `panda upload delete`. So operator-only
  operations stay unavailable, and panda never signs hosted panda in to a
  proxy. panda follows no redirect from its server, so a redirect cannot
  carry the bearer, arguments or upload bytes elsewhere.
- Every command gets exactly the connection's grant: `panda search` lists
  only the operations it may use, the commands panda builds from the
  connection's catalog run only those, and a call outside it fails with 403.
- `server.url` must be https unless it is a loopback address, so the token
  never crosses the network in the clear. panda refuses `server.auth` in a
  `config.yaml` it found in the working directory, as it refuses `access`
  there; name the config with `--config` or `$PANDA_CONFIG`, or keep it in
  `~/.config/panda`.
- A `panda` without `server.auth` pointed at hosted panda says to set
  `auth.mode: hosted` under `server` and run `panda auth login`.
- `panda upload` keeps the upload private to the person who approved the
  connection; they publish it from its preview page, signed in. `--public` and
  `--team` need a server you run yourself.
- `panda search eips` takes `--status` but not `--category` or `--type` on
  hosted panda, since its search filters EIPs by status only.
- panda-server ignores `server.auth`.

## Notes

- the proxy sends every ClickHouse request with `readonly=2`: queries can read
  and change settings (`SETTINGS`, `default_format`) but cannot write or lower
  `readonly`. ClickHouse refuses that change for a user whose profile has
  `readonly=1`, failing every query, so give the proxy's ClickHouse users
  `readonly=0` or `readonly=2`
- the proxy forwards only the Prometheus read APIs, for every caller;
  anything else (remote write, delete, admin, lifecycle and status
  endpoints) gets a 403: `GET` or `POST` `/api/v1/query`, `query_range`,
  `series` and `labels`; `GET` `/api/v1/label/<name>/values`,
  `/api/v1/metadata` and `/api/v1/status/buildinfo`
- there is no client-side `proxy.mode`
- `panda` does not embed the proxy
- if the server is not running, `panda` cannot query anything
