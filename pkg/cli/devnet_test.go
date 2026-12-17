package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
		status int
		body   string
	}{
		"refused":        {http.StatusForbidden, `{"error":"no proxy mints devnet tokens for you"}`},
		"no such devnet": {http.StatusNotFound, `{"error":"no active devnet \"../evil\""}`},
		"empty answer":   {http.StatusOK, `{"kind":"object","data":{"network":"devnet-a"}}`},
		"blank token":    {http.StatusOK, `{"kind":"object","data":{"network":"devnet-a","token":"\n"}}`},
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

func TestDevnetRequestPayload(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Equal(t, "/api/v1/operations/devnet.request", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"args":{"network":"net","service":"spamoor","method":"POST","path":"/api/items","query":{"filter":"a=b"},"body":{"active":false}}}`, string(body))
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	setClientConfig(t, srv.URL)
	t.Cleanup(func() { devnetRequestData = ""; devnetRequestQuery = nil })
	_, _, err := runPandaCommand(t, "devnets", "request", "net", "spamoor", "post", "/api/items", "--data", `{"active":false}`, "--query", "filter=a=b")
	require.NoError(t, err)
	require.Equal(t, int32(1), requests.Load())
}
