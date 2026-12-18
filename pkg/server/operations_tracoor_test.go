package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

const tracoorTestID = "11111111-2222-3333-4444-555555555555"

func TestTracoorListArtifactsBuildsRequest(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{"beacon_states":[]}`, contentType: "application/json"}
	svc := newTracoorOperationService(transport)

	captures := executeTyped[operations.TracoorCaptures](t, svc, operations.TracoorListArtifacts.ID, map[string]any{
		"network":               "testnet",
		"artifact":              "beacon_state",
		"node":                  "node-1",
		"slot":                  14535165,
		"beacon_implementation": "lighthouse",
	})
	assert.Equal(t, operations.TracoorCaptures{Artifact: "beacon_state", Captures: []operations.TracoorCapture{}}, captures)

	require.NotNil(t, transport.last)
	assert.Equal(t, "/v1/api/list-beacon-state", transport.last.URL.EscapedPath())
	assert.JSONEq(t, `{
		"node": "node-1",
		"slot": 14535165,
		"beacon_implementation": "lighthouse",
		"pagination": {"limit": 100, "offset": 0}
	}`, string(transport.lastBody))
}

func TestTracoorOperationsRefuseBadArgumentsBeforeCallingTracoor(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{}`, contentType: "application/json"}
	svc := newTracoorOperationService(transport)

	for _, tc := range []struct {
		id      string
		args    map[string]any
		message string
	}{
		{operations.TracoorListArtifacts.ID, map[string]any{"artifact": "beacon_cake"}, "artifact must be one of"},
		{operations.TracoorListArtifacts.ID, map[string]any{"artifact": "execution_block_trace", "state_root": "0xabc"}, "state_root does not filter execution_block_trace"},
		{operations.TracoorCountArtifacts.ID, map[string]any{"artifact": "execution_block_trace", "slot": 123}, "slot does not filter execution_block_trace"},
		{operations.TracoorCountArtifacts.ID, map[string]any{"artifact": "beacon_state", "index": 1}, "index does not filter beacon_state"},
		{operations.TracoorListArtifacts.ID, map[string]any{"artifact": "beacon_state", "order_by": "fetched_at; DROP TABLE beacon_state"}, "order_by must match"},
		{operations.TracoorListArtifacts.ID, map[string]any{"artifact": "beacon_state", "id": "abc/def?x=1"}, "id must match"},
		{operations.TracoorListUniqueValues.ID, map[string]any{"artifact": "beacon_state", "fields": []any{"node", "block_extra_data"}}, `unknown field "block_extra_data"`},
		{operations.TracoorListUniqueValues.ID, map[string]any{"artifact": "beacon_state", "fields": []any{}}, "fields is required"},
		{operations.TracoorDownloadURL.ID, map[string]any{"artifact": "beacon_state", "id": "abc/def?x=1"}, "id must match"},
		{operations.TracoorLinkArtifact.ID, map[string]any{"artifact": "beacon_state", "id": "some id"}, "id must match"},
	} {
		tc.args["network"] = "testnet"
		_, _, err := executeAsOperator(t, svc, tc.id, tc.args)
		assert.Equal(t, http.StatusBadRequest, resultStatus(operations.Media{}, err), "%s %v", tc.id, tc.args)
		assert.ErrorContains(t, err, tc.message)
	}

	assert.Zero(t, transport.calls)
}

func TestTracoorCountArtifactsParsesStringCount(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{"count":"301406"}`, contentType: "application/json"}
	svc := newTracoorOperationService(transport)

	assert.Equal(t, operations.TracoorCount{Artifact: "beacon_block", Count: 301406},
		executeTyped[operations.TracoorCount](t, svc, operations.TracoorCountArtifacts.ID, map[string]any{"network": "testnet", "artifact": "beacon_block"}))
	assert.Equal(t, "/v1/api/count-beacon-block", transport.last.URL.EscapedPath())
	assert.JSONEq(t, `{}`, string(transport.lastBody), "a count sends no pagination or id")
}

func TestTracoorListUniqueValuesForwardsFields(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{"node":["a"]}`, contentType: "application/json"}
	svc := newTracoorOperationService(transport)

	assert.Equal(t, operations.TracoorUniqueValues{"node": {"a"}, "block_extra_data": {}},
		executeTyped[operations.TracoorUniqueValues](t, svc, operations.TracoorListUniqueValues.ID, map[string]any{
			"network":  "testnet",
			"artifact": "execution_bad_block",
			"fields":   []any{"node", "block_extra_data"},
		}))
	assert.Equal(t, "/v1/api/list-unique-execution-bad-block-values", transport.last.URL.EscapedPath())
	assert.JSONEq(t, `{"fields": ["node", "block_extra_data"]}`, string(transport.lastBody))
}

func TestTracoorLinksAndDownloadURLs(t *testing.T) {
	t.Parallel()

	svc := newTracoorOperationService(nil)

	for _, tc := range []struct {
		id   string
		args map[string]any
		url  string
	}{
		{operations.TracoorDownloadURL.ID, map[string]any{"artifact": "beacon_state", "id": tracoorTestID}, "https://tracoor.example.com/download/beacon_state/" + tracoorTestID},
		{operations.TracoorLinkArtifact.ID, map[string]any{"artifact": "beacon_bad_block"}, "https://tracoor.example.com/beacon_bad_block"},
		{operations.TracoorLinkArtifact.ID, map[string]any{"artifact": "beacon_bad_block", "id": tracoorTestID}, "https://tracoor.example.com/beacon_bad_block/" + tracoorTestID},
	} {
		tc.args["network"] = "testnet"
		assert.Equal(t, tc.url, executeTyped[operations.Link](t, svc, tc.id, tc.args).URL, "%s %v", tc.id, tc.args)
	}
}

func TestTracoorUnknownNetwork(t *testing.T) {
	t.Parallel()

	svc := newTracoorOperationService(nil)

	_, _, err := executeAsOperator(t, svc, operations.TracoorGetConfig.ID, map[string]any{"network": "nope"})
	assert.Equal(t, http.StatusNotFound, resultStatus(operations.Media{}, err))
}

func TestTracoorListNetworksSkipsNetworksWithoutTracoor(t *testing.T) {
	t.Parallel()

	svc := newTracoorOperationService(nil)
	svc.cartographoorClient = tracoorOperationCartographoor{networks: map[string]discovery.Network{
		"testnet": {Name: "testnet", Status: "active", ServiceURLs: &discovery.ServiceURLs{Tracoor: "https://tracoor.example.com"}},
		"bare":    {Name: "bare", Status: "active"},
	}}

	assert.Equal(t, operations.ServiceNetworks{Networks: []operations.ServiceNetwork{{Name: "testnet", URL: "https://tracoor.example.com"}}},
		executeTyped[operations.ServiceNetworks](t, svc, operations.TracoorListNetworks.ID, map[string]any{}))
}

func newTracoorOperationService(transport http.RoundTripper) *service {
	log := logrus.New()
	log.SetOutput(io.Discard)

	httpClient := http.DefaultClient
	if transport != nil {
		httpClient = &http.Client{Transport: transport}
	}

	return &service{
		log:        log,
		httpClient: httpClient,
		cartographoorClient: tracoorOperationCartographoor{
			networks: map[string]discovery.Network{
				"testnet": {
					Name:        "testnet",
					Status:      "active",
					ServiceURLs: &discovery.ServiceURLs{Tracoor: "https://tracoor.example.com"},
				},
			},
		},
	}
}

func newTracoorOpRequest(t *testing.T, args map[string]any) *http.Request {
	t.Helper()

	body, err := json.Marshal(operations.Request{Args: args})
	require.NoError(t, err)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/runtime/operations/tracoor",
		io.NopCloser(bytes.NewReader(body)),
	)
	req.Header.Set("Content-Type", "application/json")

	return req
}

type tracoorOperationCartographoor struct {
	networks map[string]discovery.Network
}

func (c tracoorOperationCartographoor) Start(_ context.Context) error { return nil }
func (c tracoorOperationCartographoor) Stop() error                   { return nil }
func (c tracoorOperationCartographoor) GetAllNetworks() map[string]discovery.Network {
	return c.networks
}
func (c tracoorOperationCartographoor) GetActiveNetworks() map[string]discovery.Network {
	return c.networks
}
func (c tracoorOperationCartographoor) GetNetwork(name string) (discovery.Network, bool) {
	network, ok := c.networks[name]
	return network, ok
}
func (c tracoorOperationCartographoor) GetGroup(_ string) (map[string]discovery.Network, bool) {
	return nil, false
}
func (c tracoorOperationCartographoor) GetGroups() []string { return nil }
func (c tracoorOperationCartographoor) GetActiveGroups() map[string][]string {
	return nil
}
func (c tracoorOperationCartographoor) IsDevnet(_ discovery.Network) bool {
	return false
}
func (c tracoorOperationCartographoor) GetClusters(_ discovery.Network) []string {
	return nil
}
