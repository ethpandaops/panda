# 🐼 Panda

Your gateway to the [ethpandaops](https://github.com/ethpandaops) ecosystem. It's a CLI and an MCP server that talk to ClickHouse, Prometheus, and Ethereum nodes so you don't have to wrangle credentials or know each API individually.

Read more: https://ethpandaops.io/posts/panda/

## Architecture

```text
panda CLI / MCP client -> panda-server (your machine) -> proxy (holds credentials) -> ClickHouse, Prometheus, Ethereum nodes
```

The `panda` CLI and the server run on your machine. Credentials stay in the proxy.

## Getting Started

The server always runs locally on your machine. The two deployment modes differ only in where the credential proxy runs.

### Prerequisites

- [Docker](https://docs.docker.com/get-docker/) with the Compose plugin
- A terminal

### Install

```bash
curl -sSfL https://raw.githubusercontent.com/ethpandaops/panda/master/scripts/install.sh | sh
```

This installs the `panda` CLI to `~/.local/bin/`.

### Mode 1: Hosted Proxy (recommended)

Use the ethpandaops-hosted proxy at `panda-proxy.ethpandaops.io`. You get access to shared Xatu ClickHouse data and Prometheus without managing any credentials.

```bash
# Set up everything: pull images, write config, authenticate, start server
panda init

# Verify
panda server status
panda datasources
```

`panda init` walks you through:
1. Checking Docker and pulling the server image
2. Writing config files to `~/.config/panda/`
3. Opening a browser for GitHub OAuth login against the hosted proxy
4. Starting the server container

### Mode 2: Local Proxy (bring your own credentials)

Run your own proxy when you have direct access to datasource credentials (ClickHouse, Prometheus, etc.).

```bash
# 1. Initialize with your local proxy URL, skip hosted auth
panda init --proxy-url http://host.docker.internal:18081 --skip-auth
```

> **Note:** The server runs inside a Docker container, so it cannot reach `localhost` on your host machine. Use `host.docker.internal` (macOS/Windows) or `172.17.0.1` (Linux) to point at a proxy running on your host.

```bash
# 2. Create a proxy config with your credentials
cat > proxy-config.yaml <<'EOF'
server:
  listen_addr: ":18081"
auth:
  mode: none
clickhouse:
  - name: my-cluster
    host: "clickhouse.example.com"
    port: 8443
    database: default
    username: "user"
    password: "pass"
    secure: true
EOF

# 3. Run the proxy (using the same Docker image)
docker run -d --name panda-proxy \
  -p 18081:18081 \
  -v $(pwd)/proxy-config.yaml:/config/proxy-config.yaml:ro \
  --entrypoint /app/panda-proxy \
  ethpandaops/panda:server-latest \
  --config /config/proxy-config.yaml

# 4. Verify
panda server status
panda datasources
```

See [proxy-config.example.yaml](proxy-config.example.yaml) for the full set of configurable datasources (Prometheus, Ethereum nodes, etc.).

### Verify it works

```bash
panda datasources                          # List available datasources
panda schema                               # Show ClickHouse table schemas
```

## Client Setup

Agents can use panda through the `panda` CLI (give them a shell with `panda` on the PATH) or through MCP. The MCP endpoint offers three tools, the same ones hosted panda offers: `search` finds operations and their arguments plus examples, runbooks, EIPs and consensus specs; `query` runs read operations; `trigger` runs operations with side effects, such as starting a workflow. It also serves read-only resources (guides, schemas, datasets). Faucet claims and uploads are CLI-only.

**Claude Code** — add to `~/.claude.json`:

```json
{
  "mcpServers": {
    "ethpandaops-panda": {
      "type": "http",
      "url": "http://localhost:2480/mcp"
    }
  }
}
```

**Claude Desktop** — add to `~/Library/Application Support/Claude/claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "ethpandaops-panda": {
      "command": "npx",
      "args": ["-y", "mcp-remote", "http://localhost:2480/mcp", "--allow-http"]
    }
  }
}
```

### Skills

Install [agent skills](https://github.com/vercel-labs/skills) for AI coding assistants:

```bash
npx skills add ethpandaops/panda              # the user-facing skills
npx skills add ethpandaops/panda --skill install-mcp    # register panda as an MCP server
npx skills add ethpandaops/panda --skill install-panda  # installation guide
npx skills add ethpandaops/panda --skill maintaining-lean-projects  # large Lean 4 / Lake projects
```

The user-facing skills are `install-panda`, `install-mcp`, `query`, `investigate`, and
`maintaining-lean-projects`.
The repo-contributor skills (`self-play`, `create-runbook`, `create-module`) are marked
`metadata.internal: true`, so they stay in this repo for development and are excluded
from `npx skills add` unless you set `INSTALL_INTERNAL_SKILLS=1`.

### Auth

The hosted proxy requires authentication via GitHub OAuth. If you used `panda init` with the default hosted proxy, auth is handled during setup. To re-authenticate or refresh:

```bash
panda auth login
```

When the proxy lists Kubernetes clusters or SSH hosts for you, `panda auth
login` also signs you in at their issuer, in the same browser, so kubectl and
ssh never wait on one. It changes neither your kubeconfig nor your ssh config;
`panda kube setup` and `panda ssh setup` do that when you run them.

Local proxies with `auth.mode: none` do not require authentication.

Non-interactive deployments (bots, CI) can authenticate with an OIDC
service account instead: set `proxies[].auth.mode: "client_credentials"`
with `issuer_url`, `client_id`, `username`, and `password` (see
`config.example.yaml`). Access tokens are minted on demand from the
issuer's token endpoint and cached in memory only — no `panda auth login`
and no credential files.

### Kubernetes

When the proxy lists Kubernetes clusters, `panda kube setup` adds a kubeconfig
context for each cluster; kubectl then gets short-lived tokens from
`panda kube token`. `panda kubectl` runs kubectl 1.31 or newer, downloading a
pinned, checksummed kubectl when yours is older. See [docs/kube.md](docs/kube.md).

### SSH

When the proxy lists an SSH CA, `panda ssh HOST.DOMAIN` logs in with a
short-lived certificate for that host, through the jump host, after the same
sign-in. It has its own SSH client, so it needs no OpenSSH. `panda ssh setup`
lets plain ssh, scp and rsync do the same. See
[docs/ssh.md](docs/ssh.md).

### Time-limited access

When the proxy lists an approvals service, `panda access request` asks for
access you don't have, for a limited time, and prints the link a person opens
to approve it. See [docs/access.md](docs/access.md).

## Server Management

```bash
panda server start      # Start the server container
panda server stop       # Stop the server container
panda server restart    # Restart the server container
panda server status     # Show container status and health
panda server logs       # Stream server logs
panda server update     # Pull latest images and restart
```

## Development

```bash
cp config.example.yaml config.yaml
cp proxy-config.example.yaml proxy-config.yaml
docker compose up -d
```

```bash
make build              # Build panda-server and panda
make build-proxy        # Build standalone proxy binary
make test               # Run tests with race detector
make lint               # Run golangci-lint
make docker             # Build server Docker image
```

See [docs/architecture.md](docs/architecture.md) for the full boundary definition and [docs/deployments.md](docs/deployments.md) for deployment modes.

## License

MIT
