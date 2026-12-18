package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

func TestCBTIDPassthroughEscapesIdentifier(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: string(recorded(t, "cbt_mainnet_external_model.json")), contentType: "application/json"}
	svc := newCBTOperationService(transport)
	rec := httptest.NewRecorder()

	handled := serveAsOperator(svc, "cbt.get_external_model", rec, newCBTOpRequest(t, map[string]any{
		"network": "testnet",
		"id":      "abc/def?x=1",
	}))

	require.True(t, handled)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, transport.last)
	assert.Equal(t, "/api/v1/models/external/abc%2Fdef%3Fx=1", transport.last.URL.EscapedPath())
	assert.Empty(t, transport.last.URL.RawQuery)
}

func TestCBTDebugCoverageBuildsPositionPath(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: string(recorded(t, "cbt_mainnet_debug_coverage.json")), contentType: "application/json"}
	svc := newCBTOperationService(transport)
	rec := httptest.NewRecorder()

	handled := serveAsOperator(svc, "cbt.debug_coverage", rec, newCBTOpRequest(t, map[string]any{
		"network":  "testnet",
		"id":       "mainnet.fct_block",
		"position": 1749600000,
	}))

	require.True(t, handled)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, transport.last)
	assert.Equal(t,
		"/api/v1/models/transformations/mainnet.fct_block/coverage/1749600000",
		transport.last.URL.EscapedPath())
}

func TestCBTDebugCoverageRequiresPosition(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{}`, contentType: "application/json"}
	svc := newCBTOperationService(transport)
	rec := httptest.NewRecorder()

	handled := serveAsOperator(svc, "cbt.debug_coverage", rec, newCBTOpRequest(t, map[string]any{
		"network": "testnet",
		"id":      "mainnet.fct_block",
	}))

	require.True(t, handled)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Nil(t, transport.last)
}

func TestCBTExternalBoundsTakesNoDatabase(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: string(recorded(t, "cbt_mainnet_external_bounds.json")), contentType: "application/json"}
	svc := newCBTOperationService(transport)
	rec := httptest.NewRecorder()

	handled := serveAsOperator(svc, "cbt.get_external_bounds", rec, newCBTOpRequest(t, map[string]any{
		"network":  "testnet",
		"database": "mainnet",
	}))

	require.True(t, handled)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Nil(t, transport.last, "an argument CBT's bounds route does not take never reaches it")

	rec = httptest.NewRecorder()
	require.True(t, serveAsOperator(svc, "cbt.get_external_bounds", rec, newCBTOpRequest(t, map[string]any{"network": "testnet"})))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotNil(t, transport.last)
	assert.Equal(t, "/api/v1/models/external/bounds", transport.last.URL.EscapedPath())
	assert.Empty(t, transport.last.URL.RawQuery)
}

func TestCBTScheduledRunsForwardsDatabaseArg(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: string(recorded(t, "cbt_mainnet_scheduled_runs.json")), contentType: "application/json"}
	svc := newCBTOperationService(transport)
	rec := httptest.NewRecorder()

	handled := serveAsOperator(svc, "cbt.get_scheduled_runs", rec, newCBTOpRequest(t, map[string]any{
		"network":  "testnet",
		"database": "mainnet",
	}))

	require.True(t, handled)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, transport.last)
	assert.Equal(t, "/api/v1/models/transformations/runs", transport.last.URL.EscapedPath())
	assert.Equal(t, "database=mainnet", transport.last.URL.RawQuery)
}

func TestCBTLinkModelEscapesPathSegments(t *testing.T) {
	t.Parallel()

	svc := newCBTOperationService(nil)
	rec := httptest.NewRecorder()

	handled := serveAsOperator(svc, "cbt.link_model", rec, newCBTOpRequest(t, map[string]any{
		"network": "testnet",
		"id":      "db/name.table/name?x=1",
	}))

	require.True(t, handled)
	require.Equal(t, http.StatusOK, rec.Code)
	renderRecorded(t, "cbt.link_model", rec)

	var link operations.Link
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &link))
	assert.Equal(t, "https://cbt.testnet.ethpandaops.io/models/db%2Fname/table%2Fname%3Fx=1", link.URL)
}

func TestServiceAnswersOverTheLimitAreRefused(t *testing.T) {
	t.Parallel()

	const limit = 16 << 20

	for size, want := range map[int]int{limit: http.StatusOK, limit + 1: http.StatusBadGateway} {
		body := `{"interval_types":{}}`
		transport := &recordingTransport{body: strings.Repeat(" ", size-len(body)) + body, contentType: "application/json"}
		rec := httptest.NewRecorder()

		handled := serveAsOperator(newCBTOperationService(transport), "cbt.get_interval_types", rec, newCBTOpRequest(t, map[string]any{"network": "testnet"}))

		require.True(t, handled)
		assert.Equal(t, want, rec.Code, "a CBT answer of %d bytes", size)

		validators := string(recorded(t, "dora_validators_hoodi.json"))
		dora, _ := recordedUpstream(t, map[string]recordedAnswer{"GET /api/v1/validators": {body: []byte(strings.Repeat(" ", size-len(validators)) + validators)}})

		_, _, err := executeAsOperator(t, newDoraOperationService(dora.Client(), dora.URL), operations.DoraGetValidators.ID, map[string]any{"network": "testnet"})
		assert.Equal(t, want, resultStatus(operations.Media{}, err), "a Dora answer of %d bytes: %v", size, err)
	}
}

func newCBTOperationService(transport http.RoundTripper) *service {
	log := logrus.New()
	log.SetOutput(io.Discard)

	httpClient := http.DefaultClient
	if transport != nil {
		httpClient = &http.Client{Transport: transport}
	}

	return &service{
		log:        log,
		httpClient: httpClient,
		cartographoorClient: cbtOperationCartographoor{
			networks: map[string]discovery.Network{
				"testnet": {
					Name:   "testnet",
					Status: "active",
				},
			},
		},
	}
}

func newCBTOpRequest(t *testing.T, args map[string]any) *http.Request {
	t.Helper()

	body, err := json.Marshal(operations.Request{Args: args})
	require.NoError(t, err)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/runtime/operations/cbt",
		io.NopCloser(bytes.NewReader(body)),
	)
	req.Header.Set("Content-Type", "application/json")

	return req
}

type cbtOperationCartographoor struct {
	networks map[string]discovery.Network
}

func (c cbtOperationCartographoor) Start(_ context.Context) error { return nil }
func (c cbtOperationCartographoor) Stop() error                   { return nil }
func (c cbtOperationCartographoor) GetAllNetworks() map[string]discovery.Network {
	return c.networks
}
func (c cbtOperationCartographoor) GetActiveNetworks() map[string]discovery.Network {
	return c.networks
}
func (c cbtOperationCartographoor) GetNetwork(name string) (discovery.Network, bool) {
	network, ok := c.networks[name]
	return network, ok
}
func (c cbtOperationCartographoor) GetGroup(_ string) (map[string]discovery.Network, bool) {
	return nil, false
}
func (c cbtOperationCartographoor) GetGroups() []string { return nil }
func (c cbtOperationCartographoor) GetActiveGroups() map[string][]string {
	return nil
}
func (c cbtOperationCartographoor) IsDevnet(_ discovery.Network) bool {
	return false
}
func (c cbtOperationCartographoor) GetClusters(_ discovery.Network) []string {
	return nil
}
