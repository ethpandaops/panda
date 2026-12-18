package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

func TestDevnetRelayCommandsLiveUnderDevnets(t *testing.T) {
	for _, name := range []string{"services", "request"} {
		cmd, _, err := rootCmd.Find([]string{"devnets", name})
		require.NoError(t, err)
		assert.Equal(t, name, cmd.Name())
	}

	cmd, _, err := rootCmd.Find([]string{"devnet", "list"})
	require.NoError(t, err)
	assert.Equal(t, "list", cmd.Name())
	assert.Equal(t, "devnets", cmd.Parent().Name())
}

func TestDevnetTokenPrintsOnlyTheToken(t *testing.T) {
	var recorded recordedOperation
	devnetOperationServer(t, `{"network":"devnet-a","token":"eyJ.minted.jwt",`+
		`"user":"alice@example.com","expires_at":"2026-12-17T13:00:00Z"}`, &recorded)

	assert.Equal(t, "eyJ.minted.jwt\n", runDevnetCommand(t, "devnets", "token", "devnet-a"))
	assert.Equal(t, "/api/v2/operations/devnet.token", recorded.id)
	assert.Equal(t, map[string]any{"network": "devnet-a"}, recorded.args)

	t.Cleanup(func() { outputFormat = "text" })

	assert.JSONEq(t, `{"network":"devnet-a","token":"eyJ.minted.jwt","user":"alice@example.com","expires_at":"2026-12-17T13:00:00Z"}`,
		runDevnetCommand(t, "devnets", "token", "devnet-a", "-o", "json"))
}

func TestDevnetTokenFailsWithoutPrintingAToken(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"refused":        {http.StatusForbidden, `{"error":"no proxy mints devnet tokens for you"}`},
		"no such devnet": {http.StatusNotFound, `{"error":"no active devnet \"../evil\""}`},
		"empty answer":   {http.StatusOK, `{"network":"devnet-a"}`},
		"blank token":    {http.StatusOK, `{"network":"devnet-a","token":"\n"}`},
		"old envelope":   {http.StatusOK, `{"kind":"object","data":{"network":"devnet-a","token":"eyJ.minted.jwt"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if serveCatalog(w, r, operatorCatalog()) {
					return
				}

				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(server.Close)
			setClientConfig(t, server.URL)

			var err error

			out := captureStdout(t, func() { _, err = runCommand(t, "text", "devnets", "token", "../evil") })
			require.Error(t, err)
			assert.Empty(t, out)
		})
	}
}

func TestDevnetTokenFailsWhenItCannotWriteTheToken(t *testing.T) {
	var recorded recordedOperation
	devnetOperationServer(t, `{"network":"devnet-a","token":"eyJ.minted.jwt"}`, &recorded)

	closed, err := os.CreateTemp(t.TempDir(), "stdout")
	require.NoError(t, err)
	require.NoError(t, closed.Close())

	original := os.Stdout
	os.Stdout = closed
	t.Cleanup(func() { os.Stdout = original; outputFormat = "text" })

	for _, format := range []string{"text", "json"} {
		outputFormat = format

		require.NoError(t, prepareCommands(context.Background(), []string{"devnets", "token", "devnet-a"}))

		cmd, rest, err := rootCmd.Find([]string{"devnets", "token", "devnet-a"})
		require.NoError(t, err)
		require.NoError(t, cmd.ParseFlags(rest))
		assert.Error(t, cmd.RunE(cmd, cmd.Flags().Args()), format)
	}
}

func TestDevnetRequestPayload(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveCatalog(w, r, operatorCatalog()) {
			return
		}

		requests.Add(1)
		assert.Equal(t, "/api/v2/operations/devnet.request", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"args":{"network":"net","service":"spamoor","method":"post","path":"/api/items","query":{"filter":"a=b"},"body":{"active":false,"count":18446744073709551615}}}`, string(body))
		assert.Contains(t, string(body), `"count":18446744073709551615`, "a 64-bit integer in --data survives")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	setClientConfig(t, srv.URL)
	_, _, err := runPandaCommand(t, "devnets", "request", "net", "spamoor", "post", "/api/items", "--data", `{"active":false,"count":18446744073709551615}`, "--query", "filter=a=b")
	require.NoError(t, err)
	require.Equal(t, int32(1), requests.Load())
}

func TestDevnetServicesCallsDevnetListNetworks(t *testing.T) {
	networks := `{"networks":[{"name":"hegota-devnet-0","services":{` +
		`"upgradoor":{"url":"https://upgradoor.hegota-devnet-0.ethpandaops.io","relayed":false},` +
		`"spamoor":{"url":"https://spamoor.hegota-devnet-0.ethpandaops.io","relayed":true}}}]}`
	calls := operationServer(t, map[string]operationAnswer{
		operations.DevnetListNetworks.ID: {contentType: "application/json", body: networks},
	})

	out, err := runCommand(t, "text", "devnets", "services")
	require.NoError(t, err)
	assert.Equal(t, []recordedOperation{{id: "devnet.list_networks", args: map[string]any{}}}, *calls)

	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 2)
	assert.Regexp(t, `^hegota-devnet-0\s+spamoor\s+https://spamoor.hegota-devnet-0.ethpandaops.io\s+relayed$`, lines[0])
	assert.Regexp(t, `^hegota-devnet-0\s+upgradoor\s+\S+\s+read-only \(not relayed for you\)$`, lines[1])

	out, err = runCommand(t, "json", "devnets", "services")
	require.NoError(t, err)
	assert.JSONEq(t, networks, out)
}

func TestDevnetRequestPrintsTheServicesAnswer(t *testing.T) {

	for _, tc := range []struct{ contentType, body, text, json string }{
		{"application/json; charset=utf-8", `{"id":3}`, "{\n  \"id\": 3\n}\n", `{"id":3}`},
		{"text/plain", "OK", "OK", `{"mime_type":"text/plain","content":"OK"}`},
		{"application/yaml", "spammers:\n- id: 3\n", "spammers:\n- id: 3\n", `{"mime_type":"application/yaml","content":"spammers:\n- id: 3\n"}`},
	} {
		calls := operationServer(t, map[string]operationAnswer{operations.DevnetRequest.ID: {contentType: tc.contentType, body: tc.body}})

		out, err := runCommand(t, "text", "devnets", "request", "devnet-a", "spamoor", "put", "/api/spammer/3", "--data", `{"count":3}`)
		require.NoError(t, err)
		assert.Equal(t, tc.text, out, tc.contentType)

		*calls = nil

		out, err = runCommand(t, "json", "devnets", "request", "devnet-a", "spamoor", "put", "/api/spammer/3", "--data", `{"count":3}`)
		require.NoError(t, err)
		assert.JSONEq(t, tc.json, out, "-o json prints JSON even when the service answers %s", tc.contentType)
		assert.Equal(t, []recordedOperation{{id: "devnet.request", args: map[string]any{
			"network": "devnet-a", "service": "spamoor", "method": "put", "path": "/api/spammer/3", "body": map[string]any{"count": float64(3)},
		}}}, *calls)
	}
}
