package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDevnetRequestArgs(t *testing.T) {
	args, err := devnetRequestArgs(
		[]string{"glamsterdam-devnet-8", "assertoor", "post", "/api/v1/test_runs/schedule"},
		`{"test_id": "t1", "allow_duplicate": false}`,
		[]string{"limit=5", "filter=a=b"},
	)
	require.NoError(t, err)

	assert.Equal(t, map[string]any{
		"network": "glamsterdam-devnet-8",
		"service": "assertoor",
		"method":  "POST",
		"path":    "/api/v1/test_runs/schedule",
		"body":    map[string]any{"test_id": "t1", "allow_duplicate": false},
		"query":   map[string]any{"limit": "5", "filter": "a=b"},
	}, args)
}

func TestDevnetRequestArgsRejectsBadInput(t *testing.T) {
	_, err := devnetRequestArgs([]string{"n", "spamoor", "POST", "/api/spammer"}, `{"name":`, nil)
	assert.ErrorContains(t, err, "--data is not valid JSON")

	_, err = devnetRequestArgs([]string{"n", "spamoor", "GET", "/api/spammers"}, "", []string{"novalue"})
	assert.ErrorContains(t, err, "must be key=value")
}

func TestDevnetRelayCommandsLiveUnderDevnets(t *testing.T) {
	for _, name := range []string{"services", "request"} {
		cmd, _, err := rootCmd.Find([]string{"devnets", name})
		require.NoError(t, err)
		assert.Equal(t, name, cmd.Name())
	}

	// `devnet` is an alias of `devnets`, so it must keep reaching that command.
	cmd, _, err := rootCmd.Find([]string{"devnet", "list"})
	require.NoError(t, err)
	assert.Equal(t, "list", cmd.Name())
	assert.Equal(t, "devnets", cmd.Parent().Name())
}

func TestDevnetTokenPrintsOnlyTheToken(t *testing.T) {
	var recorded recordedOperation
	devnetOperationServer(t, `{"kind":"object","data":{"network":"devnet-a","token":"eyJ.minted.jwt",`+
		`"user":"alice@example.com","expires_at":"2026-12-17T13:00:00Z"}}`, &recorded)

	assert.Equal(t, "eyJ.minted.jwt\n", runDevnetCommand(t, "devnets", "token", "devnet-a"))
	assert.Equal(t, "/api/v1/operations/devnet.token", recorded.id)
	assert.Equal(t, map[string]any{"network": "devnet-a"}, recorded.args)

	t.Cleanup(func() { outputFormat = "text" })

	assert.JSONEq(t, `{"network":"devnet-a","token":"eyJ.minted.jwt","user":"alice@example.com","expires_at":"2026-12-17T13:00:00Z"}`,
		runDevnetCommand(t, "devnets", "token", "devnet-a", "-o", "json"))
}

func TestDevnetTokenFailsWithoutPrintingAToken(t *testing.T) {
	for name, tc := range map[string]struct {
		status  int
		body    string
		message string
	}{
		"refused":        {http.StatusForbidden, `{"error":"no proxy mints devnet tokens for you"}`, "no proxy mints devnet tokens for you"},
		"no such devnet": {http.StatusNotFound, `{"error":"no active devnet \"../evil\""}`, "no active devnet"},
		"empty answer":   {http.StatusOK, `{"kind":"object","data":{"network":"devnet-a"}}`, "without a devnet token"},
		"blank token":    {http.StatusOK, `{"kind":"object","data":{"network":"devnet-a","token":"\n"}}`, "without a devnet token"},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(server.Close)
			setClientConfig(t, server.URL)

			var err error

			out := captureStdout(t, func() { err = runDevnetToken(devnetTokenCmd, []string{"../evil"}) })
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.message)
			assert.Empty(t, out)
		})
	}
}

func TestDevnetTokenFailsWhenItCannotWriteTheToken(t *testing.T) {
	var recorded recordedOperation
	devnetOperationServer(t, `{"kind":"object","data":{"network":"devnet-a","token":"eyJ.minted.jwt"}}`, &recorded)

	closed, err := os.CreateTemp(t.TempDir(), "stdout")
	require.NoError(t, err)
	require.NoError(t, closed.Close())

	original := os.Stdout
	os.Stdout = closed
	t.Cleanup(func() { os.Stdout = original; outputFormat = "text" })

	for _, format := range []string{"text", "json"} {
		outputFormat = format
		assert.Error(t, runDevnetToken(devnetTokenCmd, []string{"devnet-a"}), format)
	}
}
