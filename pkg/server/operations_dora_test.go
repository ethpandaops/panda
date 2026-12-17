package server

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"

	"github.com/ethpandaops/panda/pkg/operations"
)

func TestDoraLinksAreExplorerURLs(t *testing.T) {
	t.Parallel()

	svc := newDoraOperationService(http.DefaultClient, "https://dora.testnet.example/")
	pubkey := "0x" + strings.Repeat("ab", 48)
	root := "0x" + strings.Repeat("cd", 32)

	for _, tc := range []struct {
		id   string
		args map[string]any
		url  string
	}{
		{operations.DoraLinkValidator.ID, map[string]any{"index_or_pubkey": "12345"}, "https://dora.testnet.example/validator/12345"},
		{operations.DoraLinkValidator.ID, map[string]any{"index_or_pubkey": pubkey}, "https://dora.testnet.example/validator/" + pubkey},
		{operations.DoraLinkSlot.ID, map[string]any{"slot_or_hash": "1000000"}, "https://dora.testnet.example/slot/1000000"},
		{operations.DoraLinkSlot.ID, map[string]any{"slot_or_hash": root}, "https://dora.testnet.example/slot/" + root},
		{operations.DoraLinkEpoch.ID, map[string]any{"epoch": "100"}, "https://dora.testnet.example/epoch/100"},
		{operations.DoraLinkAddress.ID, map[string]any{"address": "0x" + strings.Repeat("ef", 20)}, "https://dora.testnet.example/address/0x" + strings.Repeat("ef", 20)},
		{operations.DoraLinkBlock.ID, map[string]any{"number_or_hash": "23000000"}, "https://dora.testnet.example/block/23000000"},
	} {
		tc.args["network"] = "testnet"
		link := executeTyped[operations.Link](t, svc, tc.id, tc.args)
		assert.Equal(t, tc.url, link.URL, tc.id)
	}
}

func TestDoraOperationsRefuseMalformedIdentifiersBeforeCallingDora(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{}`, contentType: "application/json"}
	svc := newDoraOperationService(&http.Client{Transport: transport}, "https://dora.testnet.example")

	for _, tc := range []struct {
		id   string
		args map[string]any
	}{
		{operations.DoraGetSlot.ID, map[string]any{"slot_or_hash": "abc/def?x=1"}},
		{operations.DoraGetSlot.ID, map[string]any{"slot_or_hash": "0x1234"}},
		{operations.DoraGetEpoch.ID, map[string]any{"epoch": "-1"}},
		{operations.DoraGetValidators.ID, map[string]any{"status": "active_ongoing&limit=5000"}},
		{operations.DoraLinkEpoch.ID, map[string]any{"epoch": "latest"}},
		{operations.DoraLinkAddress.ID, map[string]any{"address": "0x12"}},
		{operations.DoraLinkBlock.ID, map[string]any{"number_or_hash": "../validators"}},
		{operations.DoraLinkValidator.ID, map[string]any{"index_or_pubkey": "0x12"}},
	} {
		tc.args["network"] = "testnet"
		_, _, err := executeAsOperator(t, svc, tc.id, tc.args)
		assert.Equal(t, http.StatusBadRequest, resultStatus(operations.Media{}, err), "%s %v", tc.id, tc.args)
	}

	assert.Zero(t, transport.calls)
}

func TestDoraOperationsRefuseADoraErrorStatus(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{"status":"ERROR: upstream index unavailable","data":null}`, contentType: "application/json"}
	svc := newDoraOperationService(&http.Client{Transport: transport}, "https://dora.testnet.example")

	_, _, err := executeAsOperator(t, svc, operations.DoraGetNetworkOverview.ID, map[string]any{"network": "testnet"})
	assert.Equal(t, http.StatusBadGateway, resultStatus(operations.Media{}, err))
	assert.Contains(t, err.Error(), "dora API error: ERROR: upstream index unavailable")
}

func TestDoraListNetworksListsNetworksWithDoraByName(t *testing.T) {
	t.Parallel()

	svc := newDoraOperationService(http.DefaultClient, "https://dora.testnet.example")
	svc.cartographoorClient = doraOperationCartographoor{networks: map[string]discovery.Network{
		"zeta":  {ServiceURLs: &discovery.ServiceURLs{Dora: "https://dora.zeta.example"}},
		"alpha": {ServiceURLs: &discovery.ServiceURLs{Dora: "https://dora.alpha.example"}},
		"bare":  {ServiceURLs: &discovery.ServiceURLs{Forky: "https://forky.bare.example"}},
		"none":  {},
	}}

	assert.Equal(t, operations.ServiceNetworks{Networks: []operations.ServiceNetwork{
		{Name: "alpha", URL: "https://dora.alpha.example"},
		{Name: "zeta", URL: "https://dora.zeta.example"},
	}}, executeTyped[operations.ServiceNetworks](t, svc, operations.DoraListNetworks.ID, map[string]any{}))

	_, _, err := executeAsOperator(t, svc, operations.DoraGetSlot.ID, map[string]any{"network": "bare", "slot_or_hash": "1"})
	assert.Equal(t, http.StatusNotFound, resultStatus(operations.Media{}, err))
	assert.Contains(t, err.Error(), `unknown network "bare". Available: [alpha zeta]`)
}

func newDoraOperationService(httpClient *http.Client, doraURL string) *service {
	log := logrus.New()
	log.SetOutput(io.Discard)

	return &service{
		log:        log,
		httpClient: httpClient,
		cartographoorClient: doraOperationCartographoor{
			networks: map[string]discovery.Network{
				"testnet": {
					Name:   "testnet",
					Status: "active",
					ServiceURLs: &discovery.ServiceURLs{
						Dora: doraURL,
					},
				},
			},
		},
	}
}

type doraOperationCartographoor struct {
	networks map[string]discovery.Network
}

func (c doraOperationCartographoor) Start(_ context.Context) error { return nil }
func (c doraOperationCartographoor) Stop() error                   { return nil }
func (c doraOperationCartographoor) GetAllNetworks() map[string]discovery.Network {
	return c.networks
}
func (c doraOperationCartographoor) GetActiveNetworks() map[string]discovery.Network {
	return c.networks
}
func (c doraOperationCartographoor) GetNetwork(name string) (discovery.Network, bool) {
	network, ok := c.networks[name]
	return network, ok
}
func (c doraOperationCartographoor) GetGroup(_ string) (map[string]discovery.Network, bool) {
	return nil, false
}
func (c doraOperationCartographoor) GetGroups() []string { return nil }
func (c doraOperationCartographoor) GetActiveGroups() map[string][]string {
	return nil
}
func (c doraOperationCartographoor) IsDevnet(_ discovery.Network) bool {
	return false
}
func (c doraOperationCartographoor) GetClusters(_ discovery.Network) []string {
	return nil
}
