# Kubernetes access

`panda kube setup` adds a kubeconfig context for every Kubernetes cluster you can reach, after one browser sign-in per issuer, which `panda auth login` has usually made already. kubectl then gets its tokens from `panda kube token`. Clusters trust an OIDC issuer, and panda exchanges your sign-in there (RFC 8693) for a short-lived token whose audience is the cluster.

```text
panda auth login [--no-browser]
panda kube setup [--cluster NAME]... [--kubeconfig PATH] [--no-browser] [--accept-changes]   # formerly kube login, still an alias
panda kube token --issuer URL --client-id ID --audience AUD [--cluster NAME] [--scope S]... [--subject-token-command CMD]
```

## The access list says which clusters there are

Each access entry is one sign-in, an issuer and a client, and the clusters and SSH settings it reaches. It holds no credentials.

```yaml
access:
  - issuer_url: https://id.example.com/o/people/
    client_id: people                       # people sign in here with the device flow
    subject_token_issuer_url: https://id.example.com/o/agents/
    subject_token_client_id: agents         # a subject token command's tokens are exchanged here
    scopes: [openid]                        # requested on every exchange; default [openid]
    # subject_token_command: workload-id --audience "$PANDA_SUBJECT_AUDIENCE"   # local config only
    kubernetes:
      - name: prod-eu                       # names the kubeconfig context, cluster and user
        server: https://prod-eu.kube.example.com
        audience: kubernetes-prod-eu
        # certificate_authority_data: LS0t...  # leave out when the server has a public certificate
    ssh:                                    # read by 'panda ssh' (docs/ssh.md); kube setup ignores it
      ca_url: https://ca.example.com
      audience: ssh-ca
      jump: jump@ssh.example.com:2222
      jump_host_key: ssh-ed25519 AAAA...
      domains: [prod-eu]
      user: root
      lifetime: 1h
```

| Field | Meaning |
| --- | --- |
| `issuer_url`, `client_id` | Required. The client people sign in to with the device flow, which also exchanges their tokens. |
| `subject_token_issuer_url`, `subject_token_client_id` | The client that exchanges a subject token command's tokens. Each defaults to `issuer_url` or `client_id`, so one entry serves people and agents that use different clients at the same identity provider. Only read from local config. |
| `scopes` | Scopes requested on every exchange. Default `[openid]`. |
| `subject_token_command` | Shell command that prints a subject token, run with `PANDA_SUBJECT_AUDIENCE` set to the exchanging issuer. Only read from local config. |
| `kubernetes[]` | `name`, `server` and `audience` are required. Names are unique across the list. |
| `ssh` | The SSH CA and jump host for `panda ssh`; see [docs/ssh.md](ssh.md). `ca_url` and `audience` are required when set. |

URLs must be `https`, or `http` on a loopback address such as `127.0.0.1` or `localhost`, and no field may hold a control character. panda refuses a list that breaks these rules.

### The proxy serves it to signed-in clients

A deployment lists its clusters once, in panda-proxy's config, under the same `access` key:

```yaml
# proxy-config.yaml
access:
  - issuer_url: https://id.example.com/o/people/
    client_id: people
    scopes: [openid]
    kubernetes:
      - {name: prod-eu, server: https://prod-eu.kube.example.com, audience: kubernetes-prod-eu}
```

panda-proxy serves it at `GET /infrastructure`, behind the same authentication and rate limits as `GET /datasources`: in `oauth` and `oidc` modes a request without a valid bearer token gets 401. With auth mode `none`, anyone who can reach the proxy can read it. The proxy refuses to start when an entry sets `subject_token_command`, because clients must never run a command a server hands them; clients also drop it from anything they receive. Clients drop a served `subject_token_issuer_url` and `subject_token_client_id` too, so a subject token command's tokens only go to an issuer and client that local config names.

```json
{"access": [{"issuer_url": "...", "client_id": "...", "scopes": ["openid"], "kubernetes": [{"name": "...", "server": "...", "audience": "...", "certificate_authority_data": "..."}],
  "ssh": {"ca_url": "...", "audience": "...", "jump": "...", "jump_host_key": "...", "domains": ["..."], "user": "...", "lifetime": "1h"}}]}
```

An entry in the proxy's config can set `groups`, so a proxy that also serves people who can't use some clusters, such as partners, lists those clusters only to the people who can:

```yaml
# proxy-config.yaml
access:
  - issuer_url: https://id.example.com/o/people/
    client_id: people
    groups: [platform, sre]                 # served only to callers in one of these groups
    kubernetes:
      - {name: prod-eu, server: https://prod-eu.kube.example.com, audience: kubernetes-prod-eu}
```

The proxy serves an entry with `groups` only to callers whose identity carries at least one of them, and an entry without `groups` to every caller. An empty list, `groups: []` or a bare `groups:`, serves the entry to nobody. The proxy reads each entry strictly, so a misspelled key such as `group` stops it from starting rather than serving the entry to everyone. An agent acting for a person through hosted panda gets no entries. The groups are the ones the proxy authorizes datasources by: an OIDC token's `groups` claim, or its `orgs` claim when it has no groups, and a GitHub user's orgs in `oauth` mode. With auth mode `none` no caller has groups, so only entries without `groups` are served. The proxy never serves the `groups` themselves, and panda's own `access` section has no `groups` field.

The panda server joins every configured proxy's list at `GET /api/v1/infrastructure`, asking each proxy as the caller with the proxy login `panda auth login` made. A proxy without the route is skipped, and any other failure fails the request. The server checks each proxy's list on its own and leaves out a list that isn't valid. It drops every entry that shares its issuer and client or a cluster name with another proxy's entry, or has an SSH domain that equals one of another proxy's, is under it or is above it, as it does with a datasource that more than one proxy lists, so no proxy can shadow or break another's entries. `panda auth login` lists the clusters and signs you in for them, and `panda kube setup` reads it.

### Your config overrides and extends it

Put an `access` section in `config.user.yaml` next to your panda config, so it survives `panda init --force`. panda reads it only from a config that `--config` or `$PANDA_CONFIG` names or from `~/.config/panda/`, and refuses one in a config whose path is relative to the working directory, such as `./config.yaml`, or the default config when `HOME` is unset or `XDG_CONFIG_HOME` is relative, since whoever wrote that directory could name a command for panda to run. panda merges it into the served list:

- Entries match on `issuer_url`, ignoring a trailing slash, and `client_id`.
- A matching local entry's non-empty fields replace the served entry's. Its `scopes` replace the served scopes, and its `ssh` block replaces the served one.
- A local cluster replaces the served cluster with the same name, wherever that cluster is, and is added otherwise.
- A local SSH domain removes that domain, the domains under it and the domains above it from every served entry, so your own entry handles those hosts and no served entry overlaps it.
- Local entries that match no served entry are added after the served ones.
- When the panda server can't be reached, or serves a list that isn't valid, panda warns and uses your `access` section alone.

The panda server ignores the section.

### panda pins the destinations of the first list it sees

The access list decides where panda sends tokens, so panda shows what it says and remembers it. `panda kube setup`, `panda ssh setup` and `panda auth login` print every destination of the entries they use, before they pin or sign in: the issuer, the subject token issuer when your config sets one, each cluster's API server, and the SSH CA and jump host with its key's fingerprint.

```text
https://id.example.com/o/people/ (client people)
  cluster prod-eu: https://prod-eu.kube.example.com
  ssh prod-eu: CA https://ca.example.com, jump host jump@ssh.example.com:2222 (SHA256:...)
```

The first time panda uses the access list, it pins every cluster and SSH domain on it in `access_pins.json` in panda's config directory, written atomically with mode 0600. A cluster's pin is its entry's issuer and client, its server and its audience. An SSH domain's pin is its entry's issuer and client, the CA URL, the jump host, the jump host key and the audience. First use needs no confirmation, so a new machine or sandbox works straight away.

After that, panda refuses a served list that changes a pinned destination or adds a new one, including one that moves a cluster or domain to another issuer, and changes nothing. An SSH domain counts as changed when any pinned domain that it equals, is under or is above has another pin, since hosts under both would go to its destination:

```text
the access list has destinations that differ from the ones panda pinned:
  cluster prod-eu: server was https://prod-eu.kube.example.com, now https://other.kube.example.com
  cluster prod-us is new: server https://prod-us.kube.example.com, audience kubernetes-prod-us, issuer https://id.example.com/o/people (client people)
check them, then run 'panda kube setup --accept-changes' to accept them
```

- `panda kube setup --accept-changes` and `panda ssh setup --accept-changes` accept the changes and additions, after printing the destinations, and pin them. No other command accepts them.
- An audience that is pinned to one destination can't move to another cluster or SSH CA at the same identity provider, even with `--accept-changes`. If a destination really moved, remove its old pin from `access_pins.json`, or put the new one in your own `access` section.
- `panda auth login`, `panda kube token`, `panda ssh` and `panda ssh cert` check the pins too, and `panda auth login` signs in at no issuer that a refused change names. kube setup writes `--cluster NAME` and `provideClusterInfo: true` into each user it owns, so kube token refuses when kubectl would send the token to a server other than the pinned one. `panda ssh cert`, which plain ssh runs from its `Match exec` hook, refuses with the command to run instead of asking.
- Destinations in your own `access` section are yours: panda pins them as they are, without the flag, so editing them needs no confirmation. Once a cluster or domain is pinned from your config, a served list that later gives it another destination is refused like any other change.
- Delete `access_pins.json` to forget every pin; the next run pins what the list says then.

## People and agents get tokens differently

People sign in with the device flow at `client_id`. panda prints the URL and code and, when it is an `https` URL and `--no-browser` isn't set, prints `Opening URL in your browser.` and opens it, and keeps the login for this machine in `logins/` in panda's config directory, refreshing it until the identity provider refuses it. That directory is apart from `credentials/`, which the server container that `panda init` sets up can read. One sign-in covers every cluster of that entry and its SSH hosts. `panda auth login` makes it right after the proxy login when panda holds none, but writes no kubeconfig. When the proxy and this entry use the same identity provider, the browser already has a session there, so this sign-in only asks you to approve its code.

panda checks that an issuer's discovery document names that issuer, and follows no redirects from the issuer, so a token request goes only to the issuer's own token endpoint.

Agents set a subject token command, in `$PANDA_SUBJECT_TOKEN_COMMAND` or the entry's `subject_token_command`; the environment wins. panda runs it for every exchange, keeps nothing, and exchanges at `subject_token_client_id`. It runs the command only for entries that your own `access` section names, by `issuer_url` and `client_id`, and takes `subject_token_issuer_url` and `subject_token_client_id` from there too, so an agent's tokens go only where its own config says:

```yaml
# config.user.yaml
access:
  - issuer_url: https://id.example.com/o/people/
    client_id: people
    subject_token_issuer_url: https://id.example.com/o/agents/
    subject_token_client_id: agents
```

With `$PANDA_SUBJECT_TOKEN_COMMAND` set, `kube setup` skips served entries that your config doesn't name and says so on stderr.

`panda kube setup` then exchanges a token for each cluster. A cluster that refuses one still gets its kubeconfig entries, is listed on stderr, and makes the command exit 1. The tokens go to the cache `panda kube token` reads, so the first kubectl call needs no exchange.

## kube setup writes only the entries it owns

panda writes a context, a cluster and a user per cluster, each named by the cluster's `name`, to `--kubeconfig`, else the first path in `$KUBECONFIG`, else `~/.kube/config`:

```yaml
users:
  - name: prod-eu
    user:
      exec:
        apiVersion: client.authentication.k8s.io/v1
        command: panda
        args: [kube, token, --cluster, prod-eu, --issuer, https://id.example.com/o/people/, --client-id, people, --audience, kubernetes-prod-eu, --scope, openid]
        interactiveMode: Never
        provideClusterInfo: true
```

With a subject token command, the args name the subject token client, and they include `--subject-token-command` when the command came from the config. A command from the environment stays there, so kubectl must run with it set.

- panda owns a user that runs `panda kube token`, the context that points at that user, and that context's cluster. When a same-named entry is someone else's, panda stops before signing in or writing anything. Rename or delete that entry, or leave the cluster out with `--cluster`.
- panda keeps the order and comments of everything else, and fields you added to its own entries, such as a context's `namespace`. It writes the file atomically with mode 0600 while holding kubectl's `<file>.lock`. Running it again with the same list changes nothing.
- panda never changes `current-context` and never removes clusters that left the list.

## panda kubectl runs a kubectl new enough for WebSockets

`panda kubectl ARGS...` runs kubectl with your arguments, unchanged. kubectl 1.31 is the first release that runs `exec`, `attach`, `cp` and `port-forward` over WebSockets by default; older ones use SPDY upgrades, which proxies in front of API servers, such as Cloudflare, often drop.

- When the `kubectl` on your `PATH` reports 1.31 or newer, panda runs it.
- Otherwise panda downloads kubectl v1.36.8 from `dl.k8s.io` once, checks it against the SHA-256 built into panda, and keeps it as `panda/bin/kubectl` in your cache directory (`~/.cache` on Linux, `~/Library/Caches` on macOS). A cached binary that no longer matches is downloaded again. 1.36 is within kubectl's one-minor version skew of Kubernetes 1.35 to 1.37.
- kubectl reads the same kubeconfig `panda kube setup` writes, so its contexts get tokens from `panda kube token`.

panda never builds kubectl in. Downloads exist for Linux and macOS on amd64 and arm64; elsewhere, install kubectl 1.31 or newer yourself.
