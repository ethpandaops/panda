package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/types"
)

func TestEthNodeListOperationsReturnUnavailableWhenEthNodeUnavailable(t *testing.T) {
	t.Parallel()

	for _, operationID := range []string{"ethnode.list_datasources", "ethnode.list_networks"} {
		t.Run(operationID, func(t *testing.T) {
			t.Parallel()

			svc := newEthNodeOperationService(t, false, nil)
			rec := httptest.NewRecorder()

			handled := svc.handleEthNodeOperation(operationID, rec, newEthNodeOpRequest(t))
			require.True(t, handled)
			require.Equal(t, http.StatusServiceUnavailable, rec.Code)
			assert.Contains(t, rec.Body.String(), "Ethnode is not enabled or no node access is available.")
		})
	}
}

func TestEthNodeListNetworksRequiresCartographoorWhenEthNodeAvailable(t *testing.T) {
	t.Parallel()

	svc := newEthNodeOperationService(t, true, nil)
	rec := httptest.NewRecorder()

	handled := svc.handleEthNodeOperation("ethnode.list_networks", rec, newEthNodeOpRequest(t))
	require.True(t, handled)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), "ethnode network discovery is unavailable")
}

func TestEthNodeCuratedBeaconPathEscapesStateIdentifier(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{}`, contentType: "application/json"}
	svc := newEthNodeOperationService(t, true, transport)

	rec := httptest.NewRecorder()
	handled := svc.handleEthNodeOperation("ethnode.get_finality_checkpoints", rec, newEthNodeOpRequestWithArgs(t, map[string]any{
		"network":  "testnet",
		"instance": "node-a",
		"state_id": "abc/def?x=1",
	}))

	require.True(t, handled)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, transport.last)
	assert.Equal(t, "/beacon/testnet/node-a/eth/v1/beacon/states/abc%2Fdef%3Fx=1/finality_checkpoints", transport.last.URL.EscapedPath())
	assert.Empty(t, transport.last.URL.RawQuery)
}

func newEthNodeOperationService(t *testing.T, ethnodeAvailable bool, transport http.RoundTripper) *service {
	t.Helper()

	if transport == nil {
		transport = &recordingTransport{}
	}

	return testRoutingService(t, transport, []proxy.ClientRoute{{
		Name:   "hosted",
		Client: &routingProxyClient{url: "https://proxy.example", token: proxy.NoAuthToken, ethnode: ethnodeAvailable, prometheus: []types.DatasourceInfo{}},
	}})
}

func newEthNodeOpRequest(t *testing.T) *http.Request {
	t.Helper()

	return newEthNodeOpRequestWithArgs(t, nil)
}

func newEthNodeOpRequestWithArgs(t *testing.T, args map[string]any) *http.Request {
	t.Helper()

	body, err := json.Marshal(operations.Request{Args: args})
	require.NoError(t, err)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/runtime/operations/ethnode",
		io.NopCloser(bytes.NewReader(body)),
	)
	req.Header.Set("Content-Type", "application/json")

	return req
}
