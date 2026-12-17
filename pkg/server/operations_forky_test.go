package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/operations"
)

func TestForkyListFramesSendsTheFilterItWasGiven(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{"data":{"frames":[],"pagination":{"total":0}}}`, contentType: "application/json"}
	svc := newForkyOperationService(&http.Client{Transport: transport}, "https://forky.testnet.example")

	page := executeTyped[operations.ForkyFrames](t, svc, operations.ForkyListFrames.ID, map[string]any{
		"network":          "testnet",
		"node":             "node-1",
		"slot":             0,
		"labels":           []any{"reorg"},
		"consensus_client": "lighthouse",
		"event_source":     "xatu_reorg_event",
		"offset":           5,
		"limit":            10,
	})
	assert.Equal(t, operations.ForkyFrames{Frames: []operations.ForkyFrameMetadata{}}, page)
	assert.Equal(t, http.MethodPost, transport.last.Method)
	assert.Equal(t, "/api/v1/metadata", transport.last.URL.Path)
	assert.JSONEq(t, `{
		"filter": {"node": "node-1", "slot": 0, "labels": ["reorg"], "consensus_client": "lighthouse", "event_source": "xatu_reorg_event"},
		"pagination": {"offset": 5, "limit": 10}
	}`, string(transport.lastBody), "slot 0 is a filter, and unset filters are left out")
}

func TestForkyOperationsRefuseMalformedArgumentsBeforeCallingForky(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{}`, contentType: "application/json"}
	svc := newForkyOperationService(&http.Client{Transport: transport}, "https://forky.testnet.example")

	for _, tc := range []struct {
		id   string
		args map[string]any
	}{
		{operations.ForkyGetFrame.ID, map[string]any{"frame_id": "abc/def?x=1"}},
		{operations.ForkyLinkFrame.ID, map[string]any{"frame_id": "0d2855c9"}},
		{operations.ForkyListFrames.ID, map[string]any{"slot": -1}},
		{operations.ForkyListFrames.ID, map[string]any{"labels": "reorg"}},
		{operations.ForkyListNodes.ID, map[string]any{"limit": "10"}},
	} {
		tc.args["network"] = "testnet"
		_, _, err := executeAsOperator(t, svc, tc.id, tc.args)
		assert.Equal(t, http.StatusBadRequest, resultStatus(operations.Media{}, err), "%s %v", tc.id, tc.args)
	}

	assert.Zero(t, transport.calls)
}

func TestForkyLinksAreUIURLs(t *testing.T) {
	t.Parallel()

	svc := newForkyOperationService(http.DefaultClient, "https://forky.testnet.example.com/")

	assert.Equal(t, "https://forky.testnet.example.com/snapshot/0d2855c9-cf83-4b0a-9d83-041f25d39bd5",
		executeTyped[operations.Link](t, svc, operations.ForkyLinkFrame.ID, map[string]any{"network": "testnet", "frame_id": "0d2855c9-cf83-4b0a-9d83-041f25d39bd5"}).URL)
	assert.Equal(t, "https://forky.testnet.example.com/node/ethpandaops/testnet/utility-node%20001",
		executeTyped[operations.Link](t, svc, operations.ForkyLinkNode.ID, map[string]any{"network": "testnet", "node": "ethpandaops/testnet/utility-node 001"}).URL,
		"node names keep their path separators")
}

func TestForkyUnknownNetworkListsAvailable(t *testing.T) {
	t.Parallel()

	svc := newForkyOperationService(http.DefaultClient, "https://forky.testnet.example.com")

	_, _, err := executeAsOperator(t, svc, operations.ForkyGetNow.ID, map[string]any{"network": "nope"})
	assert.Equal(t, http.StatusNotFound, resultStatus(operations.Media{}, err))
	assert.Contains(t, err.Error(), "testnet")
}

func TestTheQueryToolPagesAForkChoiceFrame(t *testing.T) {
	t.Parallel()

	frameID := "868382b4-094d-4b52-974a-33024dd8d01d"
	recording := recorded(t, "forky_frame_mainnet_teku.json")
	require.Greater(t, len(recording), 235_000)

	transport := &recordingTransport{body: string(recording), contentType: "application/json"}
	usage := &usageCapture{}
	svc := hostedTestService(t, transport, parityRoutes)
	svc.cartographoorClient = forkyOperationCartographoor{networks: map[string]discovery.Network{
		"mainnet": {ServiceURLs: &discovery.ServiceURLs{Forky: "https://forky.mainnet.example"}},
	}}
	c, _ := connectMCP(t, publicTestHandler(svc, asTestConnection(testConnection(svc, hosted.Permissions{}, usage.record))))

	res, err := c.CallTool(context.Background(), mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "query", Arguments: map[string]any{
		"operation": operations.ForkyGetFrame.ID,
		"args":      map[string]any{"network": "mainnet", "frame_id": frameID},
	}}})
	require.NoError(t, err)
	require.False(t, res.IsError, "%v", res.Content)
	assert.Equal(t, []string{operations.ForkyGetFrame.ID + " failed=false denied=false"}, usage.take())

	texts := resultTexts(t, res)
	require.Len(t, texts, 2)
	assert.LessOrEqual(t, len(texts[0]), agentResultLimit)
	assert.Contains(t, texts[1], "data.fork_choice_nodes")

	var paged operations.ForkyFrame

	decoder := json.NewDecoder(strings.NewReader(texts[0]))
	decoder.DisallowUnknownFields()
	require.NoError(t, decoder.Decode(&paged), "the first page is a whole frame")

	var whole struct {
		Data struct {
			Frame operations.ForkyFrame `json:"frame"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recording, &whole))

	assert.Equal(t, whole.Data.Frame.Metadata, paged.Metadata)
	assert.Equal(t, whole.Data.Frame.Data.JustifiedCheckpoint, paged.Data.JustifiedCheckpoint)
	assert.Equal(t, whole.Data.Frame.Data.FinalizedCheckpoint, paged.Data.FinalizedCheckpoint)
	require.NotEmpty(t, paged.Data.ForkChoiceNodes)
	assert.Less(t, len(paged.Data.ForkChoiceNodes), len(whole.Data.Frame.Data.ForkChoiceNodes))
	assert.Equal(t, whole.Data.Frame.Data.ForkChoiceNodes[:len(paged.Data.ForkChoiceNodes)], paged.Data.ForkChoiceNodes)
}

func newForkyOperationService(httpClient *http.Client, forkyURL string) *service {
	log := logrus.New()
	log.SetOutput(io.Discard)

	return &service{
		log:        log,
		httpClient: httpClient,
		cartographoorClient: forkyOperationCartographoor{
			networks: map[string]discovery.Network{
				"testnet": {
					Name:   "testnet",
					Status: "active",
					ServiceURLs: &discovery.ServiceURLs{
						Forky: forkyURL,
					},
				},
			},
		},
	}
}

type forkyOperationCartographoor struct {
	networks map[string]discovery.Network
}

func (c forkyOperationCartographoor) Start(_ context.Context) error { return nil }
func (c forkyOperationCartographoor) Stop() error                   { return nil }
func (c forkyOperationCartographoor) GetAllNetworks() map[string]discovery.Network {
	return c.networks
}
func (c forkyOperationCartographoor) GetActiveNetworks() map[string]discovery.Network {
	return c.networks
}
func (c forkyOperationCartographoor) GetNetwork(name string) (discovery.Network, bool) {
	network, ok := c.networks[name]
	return network, ok
}
func (c forkyOperationCartographoor) GetGroup(_ string) (map[string]discovery.Network, bool) {
	return nil, false
}
func (c forkyOperationCartographoor) GetGroups() []string { return nil }
func (c forkyOperationCartographoor) GetActiveGroups() map[string][]string {
	return nil
}
func (c forkyOperationCartographoor) IsDevnet(_ discovery.Network) bool {
	return false
}
func (c forkyOperationCartographoor) GetClusters(_ discovery.Network) []string {
	return nil
}
