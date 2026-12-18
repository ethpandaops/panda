package server

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

func TestServiceNetworkListsReadTheRecordedCartographoorNetworks(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("testdata/contracts/cartographoor_devnet_networks.json")
	require.NoError(t, err)

	var recorded struct {
		Networks map[string]discovery.Network `json:"networks"`
	}
	require.NoError(t, json.Unmarshal(data, &recorded))

	svc := newCBTOperationService(nil)
	svc.cartographoorClient = tracoorOperationCartographoor{networks: recorded.Networks}

	names := func(list operations.ServiceNetworks) []string {
		var names []string
		for _, n := range list.Networks {
			names = append(names, n.Name)
		}

		return names
	}

	for id, want := range map[string][]string{
		operations.CBTListNetworks.ID:     {"glamsterdam-devnet-8", "hegota-devnet-0", "hoodi", "mainnet", "pilot-devnet-3"},
		operations.ForkyListNetworks.ID:   {"glamsterdam-devnet-8", "hegota-devnet-0", "hoodi", "mainnet", "pilot-devnet-3"},
		operations.TracoorListNetworks.ID: {"hegota-devnet-0", "hoodi", "mainnet", "pilot-devnet-3"},
	} {
		assert.Equal(t, want, names(executeTyped[operations.ServiceNetworks](t, svc, id, map[string]any{})), id)
	}
}
