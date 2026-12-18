package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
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
			bindPlaceholders(tc.args)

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

type recordedOperation struct {
	id   string
	args map[string]any
}

func devnetOperationServer(t *testing.T, body string, recorded *recordedOperation) {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveCatalog(w, r, operatorCatalog()) {
			return
		}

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

	out, err := runCommand(t, outputFormat, args...)
	require.NoError(t, err)

	return out
}

func TestDevnetOperationCommandSendsOnlyTheFlagsSet(t *testing.T) {
	var recorded recordedOperation
	devnetOperationServer(t, `{"message": "roll started"}`, &recorded)

	runDevnetCommand(t, "upgradoor", "devnet-a", "roll",
		"--hosts", "node-1", "--hosts", "node-2", "--staggered", "--reason", "new image")

	assert.Equal(t, "/api/v2/operations/upgradoor.roll", recorded.id)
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

func TestDevnetFlagsDoNotShadowGlobalFlags(t *testing.T) {
	graftCatalog(rootCmd, operatorCatalog())

	for _, svc := range devnet.Services {
		for _, op := range svc.Operations {
			cmd, _, err := rootCmd.Find([]string{svc.Name, "<network>", op.Command})
			require.NoError(t, err)
			require.Equal(t, op.Command, cmd.Name())

			cmd.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
				assert.Nil(t, rootCmd.PersistentFlags().Lookup(f.Name), "%s %s --%s shadows a global flag", svc.Name, op.Command, f.Name)
			})

			for _, p := range op.Params {
				if p.In != "path" {
					assert.NotNil(t, cmd.Flags().Lookup(p.Flag()), "%s %s has no --%s", svc.Name, op.Command, p.Flag())
				}
			}
		}
	}
}

func TestDevnetPathArgumentsAreSentAsTheirSpecType(t *testing.T) {
	var recorded recordedOperation
	devnetOperationServer(t, `{}`, &recorded)

	runDevnetCommand(t, "spamoor", "devnet-a", "delete-spammer", "5")
	assert.Equal(t, "/api/v2/operations/spamoor.delete_spammer", recorded.id)
	assert.Equal(t, map[string]any{"network": "devnet-a", "id": float64(5)}, recorded.args)

	recorded = recordedOperation{}
	_, err := runCommand(t, "text", "spamoor", "devnet-a", "delete-spammer", "five")
	assert.Error(t, err)
	assert.Empty(t, recorded.id, "a malformed integer never reaches the server")
}
