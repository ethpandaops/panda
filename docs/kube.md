# Kubernetes access

`panda login` signs you in and adds a kubeconfig context for every Kubernetes cluster you can reach, and `panda kube setup` does the same without signing in to the proxy again. kubectl then gets its tokens from `panda kube token`. Clusters trust an OIDC issuer, and panda exchanges your sign-in there (RFC 8693) for a short-lived token whose audience is the cluster.

```text
panda login [--no-browser]
panda kube setup [--cluster NAME]... [--kubeconfig PATH] [--no-browser]
panda kube token --issuer URL --client-id ID --audience AUD [--scope S]... [--subject-token-command CMD]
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
    ssh:                                    # for 'panda ssh'; see docs/ssh.md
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
| `subject_token_issuer_url`, `subject_token_client_id` | The client that exchanges a subject token command's tokens. Each defaults to `issuer_url` or `client_id`, so one entry serves people and agents that use different clients at the same identity provider. |
| `scopes` | Scopes requested on every exchange. Default `[openid]`. |
| `subject_token_command` | Shell command that prints a subject token, run with `PANDA_SUBJECT_AUDIENCE` set to the exchanging issuer. Only read from local config. |
| `kubernetes[]` | `name`, `server` and `audience` are required. Names are unique across the list. |
| `ssh` | `ca_url`, `audience` and at least one of `domains` are required when set. Domains are unique across the list. See [ssh.md](ssh.md). |

### The proxy serves it to signed-in clients

A deployment lists its clusters once, in panda-proxy's config, under the same `access` key:

```yaml
# proxy-config.yaml
access:
  - issuer_url: https://id.example.com/o/people/
    client_id: people
    subject_token_issuer_url: https://id.example.com/o/agents/
    subject_token_client_id: agents
    scopes: [openid]
    kubernetes:
      - {name: prod-eu, server: https://prod-eu.kube.example.com, audience: kubernetes-prod-eu}
```

panda-proxy serves it at `GET /infrastructure`, behind the same authentication and rate limits as `GET /datasources`: in `oauth` and `oidc` modes a request without a valid bearer token gets 401, and any authenticated caller gets the whole list. With auth mode `none`, anyone who can reach the proxy can read it. The proxy refuses to start when an entry sets `subject_token_command`, because clients must never run a command a server hands them; clients also drop it from anything they receive.

```json
{"access": [{"issuer_url": "...", "client_id": "...", "subject_token_issuer_url": "...", "subject_token_client_id": "...",
  "scopes": ["openid"], "kubernetes": [{"name": "...", "server": "...", "audience": "...", "certificate_authority_data": "..."}],
  "ssh": {"ca_url": "...", "audience": "...", "jump": "...", "jump_host_key": "...", "domains": ["..."], "user": "...", "lifetime": "1h"}}]}
```

The panda server joins every configured proxy's list at `GET /api/v1/infrastructure`, asking each proxy as the caller with the proxy login `panda auth login` made. A proxy without the route is skipped, and any other failure fails the request. `panda login` reads it once the proxy login succeeds, and `panda kube setup` reads it on its own.

### Your config overrides and extends it

Put an `access` section in `config.user.yaml` next to your panda config, so it survives `panda init --force`. panda merges it into the served list:

- Entries match on `issuer_url`, ignoring a trailing slash, and `client_id`.
- A matching local entry's non-empty fields replace the served entry's. Its `scopes` replace the served scopes, and its `ssh` block replaces the served one.
- A local cluster replaces the served cluster with the same name, wherever that cluster is, and is added otherwise.
- Local entries that match no served entry are added after the served ones.
- When the panda server can't be reached, panda warns and uses your `access` section alone.

The panda server ignores the section.

## People and agents get tokens differently

People sign in with the device flow at `client_id`. panda prints the URL and code, opens the browser unless `--no-browser` is set, and keeps the login for this machine, refreshing it until the identity provider refuses it. One sign-in covers every cluster of that entry and its SSH hosts. `panda login` signs the server in to the proxy first; when the proxy and this entry use the same identity provider, the browser already has a session there, so this sign-in only asks you to approve its code. Once panda holds the login, later runs of `panda login` ask only for the proxy's.

Agents set a subject token command, in `$PANDA_SUBJECT_TOKEN_COMMAND` or the entry's `subject_token_command`; the environment wins. panda runs it for every exchange, keeps nothing, and exchanges at `subject_token_client_id`.

`panda kube setup`, and `panda login` after signing in, then exchanges a token for each cluster. A cluster that refuses one still gets its kubeconfig entries, is listed on stderr, and makes the command exit 1. The tokens go to the cache `panda kube token` reads, so the first kubectl call needs no exchange.

## kube setup writes only the entries it owns

panda writes a context, a cluster and a user per cluster, each named by the cluster's `name`, to `--kubeconfig`, else the first path in `$KUBECONFIG`, else `~/.kube/config`:

```yaml
users:
  - name: prod-eu
    user:
      exec:
        apiVersion: client.authentication.k8s.io/v1
        command: panda
        args: [kube, token, --issuer, https://id.example.com/o/people/, --client-id, people, --audience, kubernetes-prod-eu, --scope, openid]
        interactiveMode: Never
```

With a subject token command, the args name the subject token client, and they include `--subject-token-command` when the command came from the config. A command from the environment stays there, so kubectl must run with it set.

- panda owns a user that runs `panda kube token`, the context that points at that user, and that context's cluster. When a same-named entry is someone else's, panda stops before signing in or writing anything. Rename or delete that entry, or leave the cluster out with `--cluster`.
- panda keeps the order and comments of everything else, and fields you added to its own entries, such as a context's `namespace`. It writes the file atomically with mode 0600 while holding kubectl's `<file>.lock`. Running it again with the same list changes nothing.
- panda never changes `current-context` and never removes clusters that left the list.

## panda kubectl runs a kubectl new enough for WebSockets

`panda kubectl ARGS...` runs kubectl with your arguments, unchanged. kubectl 1.31 is the first release that runs `exec`, `attach`, `cp` and `port-forward` over WebSockets by default; older ones use SPDY upgrades, which proxies in front of API servers, such as Cloudflare, often drop.

- When the `kubectl` on your `PATH` reports 1.31 or newer, panda runs it.
- Otherwise panda downloads kubectl v1.36.8 from `dl.k8s.io` once, checks it against the SHA-256 built into panda, and keeps it as `panda/bin/kubectl` in your cache directory (`~/.cache` on Linux, `~/Library/Caches` on macOS). A cached binary that no longer matches is downloaded again. 1.36 is within kubectl's one-minor version skew of Kubernetes 1.35 to 1.37.
- kubectl reads the same kubeconfig `panda login` and `panda kube setup` write, so its contexts get tokens from `panda kube token`.

panda never builds kubectl in. Downloads exist for Linux and macOS on amd64 and arm64; elsewhere, install kubectl 1.31 or newer yourself.
