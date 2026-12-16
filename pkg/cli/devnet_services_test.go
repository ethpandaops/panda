package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/pkg/operations"
)

func TestDevnetServiceCommandsTakeTheNetworkFirst(t *testing.T) {
	for name, tc := range map[string]struct {
		args              []string
		command, network  string
		completionRequest bool
	}{
		"plain":                         {args: []string{"upgradoor", "devnet-a", "get-host", "node-1"}, command: "get-host", network: "devnet-a"},
		"global flags first":            {args: []string{"--log-level", "debug", "-o", "json", "upgradoor", "devnet-b", "list-rollouts"}, command: "list-rollouts", network: "devnet-b"},
		"global flag after the tool":    {args: []string{"upgradoor", "--output", "json", "devnet-c", "list-rollouts"}, command: "list-rollouts", network: "devnet-c"},
		"help command":                  {args: []string{"help", "upgradoor", "devnet-d", "resume"}, command: "resume", network: "devnet-d"},
		"shell completion of a command": {args: []string{cobra.ShellCompRequestCmd, "upgradoor", "devnet-e", "list-"}, command: "devnet-e", completionRequest: true},
	} {
		t.Run(name, func(t *testing.T) {
			bindDevnetNetwork(tc.args)

			args := tc.args
			if tc.completionRequest {
				args = args[1 : len(args)-1]
			}

			if args[0] == "help" {
				args = args[1:]
			}

			cmd, _, err := rootCmd.Find(args)
			require.NoError(t, err)
			assert.Equal(t, tc.command, cmd.Name())

			if tc.network != "" {
				assert.Equal(t, tc.network, cmd.Parent().Name())
			}
		})
	}
}

func TestBindDevnetNetworkAcceptsABareCompletionRequest(t *testing.T) {
	assert.NotPanics(t, func() { bindDevnetNetwork([]string{cobra.ShellCompRequestCmd}) })
}

func TestDevnetServiceCommandWithoutANetworkAsksForOne(t *testing.T) {
	args := []string{"upgradoor", "list-rollouts"}
	bindDevnetNetwork(args)

	cmd, rest, err := rootCmd.Find(args)
	require.NoError(t, err)
	assert.Equal(t, "upgradoor", cmd.Name())
	assert.ErrorContains(t, cmd.RunE(cmd, rest), "name the devnet first: panda upgradoor <network> list-rollouts")
}

type recordedOperation struct {
	id   string
	args map[string]any
}

func devnetOperationServer(t *testing.T, body string, recorded *recordedOperation) {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req operations.Request
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))

		recorded.id = r.URL.Path
		recorded.args = req.Args

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	setClientConfig(t, server.URL)
}

func runDevnetCommand(t *testing.T, args ...string) string {
	t.Helper()

	bindDevnetNetwork(args)

	cmd, rest, err := rootCmd.Find(args)
	require.NoError(t, err)
	require.NoError(t, cmd.ParseFlags(rest))

	return captureStdout(t, func() {
		require.NoError(t, cmd.RunE(cmd, cmd.Flags().Args()))
	})
}

func TestDevnetOperationCommandSendsOnlyTheFlagsSet(t *testing.T) {
	var recorded recordedOperation
	devnetOperationServer(t, `{"message": "roll started"}`, &recorded)

	runDevnetCommand(t, "upgradoor", "devnet-a", "roll",
		"--hosts", "node-1", "--hosts", "node-2", "--staggered", "--reason", "new image")

	assert.Equal(t, "/api/v1/operations/upgradoor.roll", recorded.id)
	assert.Equal(t, map[string]any{
		"network":   "devnet-a",
		"hosts":     []any{"node-1", "node-2"},
		"staggered": true,
		"reason":    "new image",
	}, recorded.args)

	runDevnetCommand(t, "upgradoor", "devnet-b", "client-policy", "--client", "prysm", "--kind", "cl", "--policy", "")

	assert.Equal(t, map[string]any{"network": "devnet-b", "client": "prysm", "kind": "cl", "policy": ""}, recorded.args,
		"an empty value set on the command line is sent: it returns the client to the kind's policy")
}

func TestDevnetOperationCommandPrintsTheTableTheSpecNames(t *testing.T) {
	var recorded recordedOperation
	devnetOperationServer(t, `{"open": [
		{"id": "r1", "title": "geth el: master to 1a2b", "team": "geth", "containerKind": "el", "state": "active", "policy": "manual", "approved": false, "paused": false},
		{"id": "r2", "title": "packages:\nopenssl", "state": "active", "policy": "auto", "approved": true, "paused": true}
	], "recent": [{"id": "r0"}], "leases": [], "recentLeases": []}`, &recorded)

	out := runDevnetCommand(t, "upgradoor", "devnet-a", "list-rollouts", "--limit", "5")

	assert.Equal(t, map[string]any{"network": "devnet-a", "limit": float64(5)}, recorded.args)
	assert.Equal(t, `ID  TITLE                    TEAM  CONTAINERKIND  STATE   POLICY  APPROVED  PAUSED
r1  geth el: master to 1a2b  geth  el             active  manual  false     false
r2  packages: openssl        -     -              active  auto    true      true
`, out)
}

func TestDevnetFlagsDoNotShadowGlobalFlags(t *testing.T) {
	for _, svc := range devnet.Services {
		for _, op := range svc.Operations {
			for _, p := range op.Params {
				name := p.Flag()
				assert.Nil(t, rootCmd.PersistentFlags().Lookup(name), "%s %s --%s shadows a global flag", svc.Name, op.Command, name)
				assert.NotEqual(t, "help", name)
			}
		}
	}
}
