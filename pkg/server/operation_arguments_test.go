package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
)

func doraListenerService(t *testing.T, transport *recordingTransport) *service {
	t.Helper()

	svc := hostedTestService(t, transport, nil)
	svc.cartographoorClient = doraOperationCartographoor{networks: map[string]discovery.Network{
		"testnet": {Name: "testnet", Status: "active", ServiceURLs: &discovery.ServiceURLs{Dora: "https://dora.testnet.example"}},
	}}

	return svc
}

func TestArgumentKeysMustMatchExactlyOnBothListeners(t *testing.T) {
	t.Parallel()

	listeners := map[string]func(*service) http.Handler{
		"trusted": func(svc *service) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				serveAsOperator(svc, operations.DoraGetValidator.ID, w, r)
			})
		},
		"public": func(svc *service) http.Handler {
			return publicTestHandler(svc, asTestConnection(testConnection(svc, hosted.Permissions{Features: []string{"uploads"}}, nil)))
		},
	}

	for name, listener := range listeners {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			transport := &recordingTransport{body: string(recorded(t, "dora_validator_hoodi_1.json")), contentType: "application/json"}
			handler := listener(doraListenerService(t, transport))

			call := func(args string) int {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/api/v2/operations/"+operations.DoraGetValidator.ID, strings.NewReader(`{"args":`+args+`}`))
				handler.ServeHTTP(rec, req)

				return rec.Code
			}

			for _, args := range []string{
				`{"network":"testnet","index_or_pubkey":"1","Network":"../x"}`,
				`{"network":"testnet","index_or_pubkey":"1","networ\u212a":"../x"}`,
				`{"network":"testnet","index_or_pubkey":"1","Index_Or_Pubkey":"0xzz"}`,
			} {
				assert.Equal(t, http.StatusBadRequest, call(args), args)
			}

			assert.Zero(t, transport.calls, "a refused key reaches no upstream")

			require.Equal(t, http.StatusOK, call(`{"network":"testnet","index_or_pubkey":"1"}`))
			assert.Equal(t, "/api/v1/validator/1", transport.last.URL.Path)
		})
	}
}

func TestBlockArchiveDownloadRefusesABadNetworkOrRootBeforeFetching(t *testing.T) {
	t.Parallel()

	fetched := 0
	archive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetched++
		_, _ = w.Write([]byte("ssz"))
	}))
	t.Cleanup(archive.Close)

	svc := blockArchiveService(t, archive)
	root := "0x" + strings.Repeat("ab", 32)

	for name, args := range map[string]map[string]any{
		"path in network":  {"network": "../../other", "slot": 1, "block_root": root},
		"query in network": {"network": "hoodi?x=", "slot": 1, "block_root": root},
		"short root":       {"network": "hoodi", "slot": 1, "block_root": "0xab"},
		"root with a path": {"network": "hoodi", "slot": 1, "block_root": root + "/../x"},
	} {
		_, _, err := executeAsOperator(t, svc, operations.BlockArchiveDownloadSSZ.ID, args)
		assert.Equal(t, http.StatusBadRequest, resultStatus(operations.Media{}, err), name)
	}

	assert.Zero(t, fetched)

	_, data, err := executeAsOperator(t, svc, operations.BlockArchiveDownloadSSZ.ID, map[string]any{"network": "hoodi", "slot": 1, "block_root": root})
	require.NoError(t, err)
	assert.True(t, bytes.Equal([]byte("ssz"), data))
}

func hostedOperation(t *testing.T, svc *service, perms hosted.Permissions, id, args string) *httptest.ResponseRecorder {
	t.Helper()

	handler := publicTestHandler(svc, asTestConnection(testConnection(svc, perms, nil)))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/operations/"+id, strings.NewReader(`{"args":`+args+`}`)))

	return rec
}

func TestHostedHTTPPassesResultsThroughWholeUpToItsLimit(t *testing.T) {
	t.Parallel()

	recording := string(recorded(t, "dora_validator_hoodi_1.json"))
	validator := func(name string) string {
		return strings.Replace(recording, `"name":"ethpandaops"`, `"name":"`+name+`"`, 1)
	}

	transport := &recordingTransport{body: validator(strings.Repeat("a", 100_000)), contentType: "application/json"}
	svc := doraListenerService(t, transport)
	args := `{"network":"testnet","index_or_pubkey":"1"}`

	rec := hostedOperation(t, svc, hosted.Permissions{}, operations.DoraGetValidator.ID, args)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Greater(t, rec.Body.Len(), 100_000, "the result is not cut at the agent limit")
	assert.True(t, json.Valid(rec.Body.Bytes()))
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "sandbox", rec.Header().Get("Content-Security-Policy"))

	transport.body = validator(strings.Repeat("a", hostedProxyResponseLimit))
	rec = hostedOperation(t, svc, hosted.Permissions{}, operations.DoraGetValidator.ID, args)
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
}

func TestHostedHTTPAnswersUpstreamErrorsAsJSON(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{status: http.StatusInternalServerError, body: "proxy exploded", contentType: "text/plain"}
	svc := hostedTestService(t, transport, []proxy.ClientRoute{{Name: "hosted", Client: &routingProxyClient{url: "https://hosted.proxy", ethnode: true}}})

	for _, call := range []struct{ id, args string }{
		{operations.WorkflowsList.ID, `{}`},
		{operations.WorkflowsRunStatus.ID, `{"workflow":"deploy","run_id":1}`},
		{operations.WorkflowsDispatch.ID, `{"workflow":"deploy"}`},
	} {
		rec := hostedOperation(t, svc, hosted.Permissions{Workflows: []string{"deploy"}}, call.id, call.args)

		var body struct {
			Error string `json:"error"`
		}

		assert.Equal(t, http.StatusInternalServerError, rec.Code, call.id)
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"), call.id)
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), call.id)
		assert.NotEmpty(t, body.Error, call.id)
	}

	assert.Equal(t, 3, transport.calls, "each call reached the proxy")
}
