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
  - `server.host` defaults to `127.0.0.1`. Docker images set
    `PANDA_SERVER_DEFAULT_HOST=0.0.0.0`. An explicit `server.host` wins.
  - Metrics use the same host and `observability.metrics_port` (default `2490`)
    unless you set `observability.metrics_addr` to a separate `host:port`.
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

`github.workflows` lists the only workflows `panda workflows` can dispatch (see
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
  # limits:                           # shared by all of one person's agents
  #   calls_per_minute: 300
  #   calls_burst: 120                # calls allowed at once before the rate applies
  #   groups:                         # raise any limit for people in a group
  #     "example-org:admins":
  #       calls_per_minute: 1000
  #       calls_burst: 400
  #       mcp_result_bytes: 1000000
  #       response_bytes: 16777216
```

- `base_url` must be https; plain http is only accepted when the host is
  exactly `localhost`, `127.0.0.1` or `[::1]`.
- `panda-server` validates `hosted:` at startup. `panda config` does not
  check hosted keys or listener requirements.
- With `hosted:`, `server.host` and `server.port` serve public requests.
  To run operator commands on the same machine, set `server.operator_address`
  to a loopback IP and port such as `127.0.0.1:2481` or `[::1]:2481`.
  This listener grants operator access without credentials. Only it accepts
  operator upload links. The server rejects host names such as `localhost`,
  non-loopback addresses and `operator_address` without `hosted:`.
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
- With a [`clusters` section](#kubectl-and-ssh-for-agents), people in chosen
  groups can also let a connection run kubectl and SSH commands.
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
  that more than one proxy lists is unavailable until only one does.
  Hosted servers require an explicit `local_proxy.enabled: false`.
- Agent request bodies are limited to 1 MiB. Proxy responses over
  `server.limits.response_bytes` (default 4 MiB) fail with "result too large".
  An MCP tool cuts a result over `server.limits.mcp_result_bytes` (default
  60,000) after a whole row or item and says how much it shows. MCP clients
  that put results straight into a model's context need that limit low.
  A result takes up to about eight times its size in memory while the server
  sends it, so give the server memory for as many large results as may run at
  once.
- `hosted.limits.groups` raises any of these limits, and the call rate, for
  people in a group of the identity provider. A person in several groups gets
  the highest of each. A change of groups applies within
  `upstream_refresh_interval`.
- The web app is embedded from `web/dist`; build it with `make build-web`
  before building the server.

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

### kubectl and SSH for agents

`hosted.clusters` lets agents run kubectl and SSH commands with nothing installed
on their side, through the operations `kubectl.read`, `kubectl.run` (`exec` and
`delete`) and `ssh.run`. Panda decides nothing about what a command may do: it
runs as the person's agent, and each cluster and the SSH CA apply their own rules.

```yaml
hosted:
  clusters:
    groups: ["example-org:operators"]       # who may use it; required
    issuer_url: "https://idp.example.com"   # where people approve it
    client_id: "panda-clusters"
    client_secret: "${CLUSTERS_CLIENT_SECRET}"
    encryption_key: "${CLUSTERS_ENCRYPTION_KEY}"   # 32 bytes, base64; its own key
    scopes: [openid]                        # requested on every token exchange
    kubernetes:
      - {name: prod-eu, server: "https://prod-eu.kube.example.com", audience: kubernetes-prod-eu}
    ssh:
      ca_url: "https://ca.example.com"
      audience: ssh-ca
      jump: "jump@ssh.example.com:2222"
      jump_host_key: "ssh-ed25519 AAAA..."
      domains: [prod-eu]                    # reaches HOST.prod-eu
      user: root
```

The fields under `kubernetes` and `ssh` mean what they do in [kube.md](kube.md)
and [ssh.md](ssh.md). The server reads them only from its own config, never from
a proxy.

- A person allows it per connection, like any other permission, and it is off by
  default. The first command then returns a link, `<base_url>/auth/clusters`,
  where they approve it at `issuer_url`. That sign-in works for that one
  connection.
- The issuer decides how long the sign-in lasts: panda sets no limit of its own.
  Set it with the client's refresh token lifetime.
- Panda stores the sign-in's refresh token encrypted with `encryption_key`, so an
  approval survives a restart. Unticking the permission or revoking the
  connection deletes the sign-in and revokes it at the issuer.
- To replace `encryption_key`, change it and restart: everyone approves again. If
  it leaked, replace `client_secret` too, which stored sign-ins need.
- Removing the section, or going back to a version without it, leaves the stored
  sign-ins valid at the issuer until they expire. Disable the client there first.
- Give every server that shares a database the same section. One without it treats
  nobody as being in `groups`, so it ends everyone's approvals.
- While a connection has an approval, panda rereads the person's groups in the
  background, which keeps their `hosted.upstream` sign-in in use. The connection
  still ends after `idle_expiry` without a call.
- For everyone outside `groups`, for connections without the permission, and on
  servers without the section, `search` doesn't list the operations and calling
  one answers that it is unknown. Panda checks the groups on every call, from an
  identity at most `upstream_refresh_interval` old.
- Every command gets its own token, exchanged (RFC 8693) for the cluster's
  `audience`, or an SSH certificate for one host that lasts 5 minutes. Neither is
  returned, logged or written to disk.
- `kubectl.read` and `kubectl.run` accept a fixed list of kubectl commands and
  flags. Flags that read a file, pick another server or identity, or follow
  output are refused.
- A command runs for 30 seconds unless the agent asks for up to 90, and returns at
  most 48 KiB of output. A person runs at most 4 commands at once and the server 16.
- The server logs each command before and after it runs, with the person, the
  connection, the identity it ran as, the target, the command and its exit code.
  It logs commands it refuses too. When a command can't be run, the agent gets a
  short error and the log has the reason.

The client at `issuer_url` needs the redirect URI
`<base_url>/auth/clusters/callback`, the authorization code, refresh token and
token exchange grants, the `offline_access` scope, and the same subject for a
person as `hosted.upstream`. Admit only the people in `groups`, and ask for
consent at every sign-in, so that nobody can collect one from a browser that is
already signed in. The tokens it exchanges for should name the agent apart from
the person.
