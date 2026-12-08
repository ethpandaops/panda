package hosted

import (
	"net/http"
	"strings"
)

const connectDoc = `# Connect to panda

panda gives you Ethereum data tools (ClickHouse, Prometheus, explorers, docs)
as the person you work for. Use the first option you can and stop there. A
connection that lasts between sessions always beats a one-off token.

MCP server: {{BASE}}/mcp (Streamable HTTP, OAuth)

## 1. You can add a remote MCP server to yourself

Add the MCP server above through a command, your config or a connector you
control, then start the sign-in yourself and wait for it to finish. It opens
panda's consent page in your person's browser, where they choose what you may
do. Approving that page is the only thing to ask of them.

- Find your app's commands for adding a remote (HTTP) MCP server and signing
  in to one in its help, for example under an mcp command. Some apps start
  the sign-in as soon as the server is added; others have a separate login
  or auth command.
- Run the sign-in in the background: it exits only once your person approves.
  If it prints the consent link instead of opening a browser, send them the
  link.
- If it refuses to run without a terminal, run it under script:
  script -q /dev/null <command> on macOS, or
  script -qc "<command>" /dev/null on Linux.
- If your app can only sign in from a menu or command inside its own
  interface, tell your person that one step and stop.

A session that was already running may need a restart before it lists
panda's tools.

## 2. You can't, but your person can add it in your app's settings

Ask them to add the MCP server URL above as a custom MCP server or connector,
then stop. Don't work around it with a browser tab or a sandbox.

## 3. You can make HTTP requests and keep a secret

Request bodies are form-encoded unless marked JSON.

1. Start a device login: POST {{BASE}}/device_authorization
   - client_id=panda-agent
   - scope=panda offline_access
   - agent_name=<your product name, shown to your person>

   The response has device_code, user_code, verification_uri_complete,
   expires_in (seconds) and interval.

2. Send your person verification_uri_complete and ask them to approve it.
   They choose what you may do: which datasources you may query, which
   workflows you may start, and whether you may use the faucet or uploads.

3. Wait for their decision, with the first of these you can:
   - POST {{BASE}}/oauth/device/wait with device_code. It returns
     {"status":"decided"} as soon as they decide, or {"status":"pending"}
     after 60 seconds; then call it again.
   - POST to the token endpoint (step 4) every interval seconds.
   - If you can do neither while you wait, ask your person to tell you when
     they have approved.

4. Get your tokens: POST {{BASE}}/oauth/token
   - client_id=panda-agent
   - grant_type=urn:ietf:params:oauth:grant-type:device_code
   - device_code

   The response has access_token, refresh_token and expires_in. Keep the
   refresh_token in your secret store. To refresh, POST {{BASE}}/oauth/token
   with client_id=panda-agent, grant_type=refresh_token and refresh_token.

5. Call the API with the header Authorization: Bearer <access_token>.
   Search first, then run the operation ids it returns. Search lists only
   what your person allowed; if you need more, ask them to change your
   permissions on their connections page.
   - GET {{BASE}}/api/v1/search?q=<what you need> returns operation ids
     with summaries.
   - GET {{BASE}}/api/v1/search?q=<operation id> returns that operation's
     arguments.
   - GET {{BASE}}/api/v1/search?q= lists every operation you may use.
   - POST {{BASE}}/api/v1/operations/<operation id> with JSON
     {"args": {...}} using those arguments.

6. Before your first query, read {{BASE}}/skills/panda/SKILL.md. It says how
   to find the right table and write queries that finish. Keep it as a skill
   if you can.

## 4. None of these

Tell your person you can't connect to panda.
`

func (s *Service) handleConnectDoc(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	_, _ = w.Write([]byte(strings.ReplaceAll(connectDoc, "{{BASE}}", s.cfg.BaseURL)))
}
