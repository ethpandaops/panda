package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

const networkListJSON = `{"networks":[
	{"id":"alpha-devnet-1","name":"devnet-1","chain_id":901,"status":"active","is_devnet":true,"devnet_group":"alpha"},
	{"id":"mainnet","name":"mainnet","chain_id":1,"status":"active","is_devnet":false}
],"groups":["alpha"],"active_devnet_groups":{"alpha":["alpha-devnet-1"]}}`

func TestNetworkListCommandsCallNetworkList(t *testing.T) {
	calls := operationServer(t, map[string]operationAnswer{
		operations.NetworkList.ID: {contentType: "application/json", body: networkListJSON},
	})

	for _, run := range []struct {
		args        []string
		devnetsOnly bool
	}{
		{[]string{"networks"}, false},
		{[]string{"networks", "list"}, false},
		{[]string{"networks", "--devnets"}, true},
		{[]string{"devnets"}, true},
		{[]string{"devnets", "list"}, true},
	} {
		*calls = nil
		setNetworksDevnetsOnly(t, false)

		out, err := runCommand(t, "text", run.args...)
		require.NoError(t, err, run.args)

		want := map[string]any{}
		if run.devnetsOnly {
			want["devnets_only"] = true
		}

		assert.Equal(t, []recordedOperation{{id: "network.list", args: want}}, *calls, run.args)
		assert.Contains(t, out, "alpha-devnet-1", run.args)
		assert.Contains(t, out, "901", run.args)
	}

	out, err := runCommand(t, "json", "networks")
	require.NoError(t, err)
	assert.JSONEq(t, networkListJSON, out, "--json prints the operation's result")
}

func TestDevnetsGroupCallsNetworkGroup(t *testing.T) {
	calls := operationServer(t, map[string]operationAnswer{
		operations.NetworkGroup.ID: {contentType: "application/json", body: `{"group":"alpha","networks":[
			{"id":"alpha-devnet-1","name":"devnet-1","chain_id":901,"status":"active","is_devnet":true,"devnet_group":"alpha"}]}`},
	})

	out, err := runCommand(t, "text", "devnets", "group", "alpha")
	require.NoError(t, err)
	assert.Equal(t, []recordedOperation{{id: "network.group", args: map[string]any{"group": "alpha"}}}, *calls)
	assert.Contains(t, out, "alpha-devnet-1")
}

func TestDevnetCommandAliasHasListSubcommand(t *testing.T) {
	assert.Contains(t, devnetsCmd.Aliases, "devnet")

	var found bool
	for _, cmd := range devnetsCmd.Commands() {
		if cmd.Name() == "list" {
			found = true
			break
		}
	}

	assert.True(t, found)
}

const networkGetJSON = `{
	"id": "fusaka-devnet-3", "name": "fusaka-devnet-3", "status": "active", "chain_id": 7088110746,
	"is_devnet": true, "devnet_group": "fusaka", "genesis_time": 1700000000,
	"forks": {
		"consensus": {"fulu": {"epoch": 18446744073709551615}, "deneb": {"epoch": 0}, "electra": {"epoch": 10, "timestamp": 1700001000}},
		"execution": {"prague": {"block": 0}}
	},
	"clients": [{"name": "geth", "version": "v1.15.0"}, {"name": "lighthouse", "version": "v6.0.0"}],
	"endpoints": {"rpc": "https://rpc.fusaka.example.com", "beacon": "https://beacon.fusaka.example.com", "dora": "https://dora.fusaka.example.com"},
	"node_inventory_url": "https://config.fusaka.example.com/api/v1/nodes/inventory"
}`

func TestNetworkDetailCommandsCallNetworkGet(t *testing.T) {
	calls := operationServer(t, map[string]operationAnswer{
		operations.NetworkGet.ID: {contentType: "application/json", body: networkGetJSON},
	})

	for command, want := range map[string][]string{
		"info":      {"7088110746", "1700000000", "https://config.fusaka.example.com/api/v1/nodes/inventory", "geth", "https://rpc.fusaka.example.com"},
		"forks":     {"consensus  deneb    epoch 0\n", "electra  epoch 10 (ts 1700001000)", "fulu     epoch 18446744073709551615", "execution  prague   block 0"},
		"clients":   {"geth", "v1.15.0", "lighthouse"},
		"endpoints": {"beacon", "https://beacon.fusaka.example.com", "dora"},
	} {
		for _, parent := range []string{"networks", "devnets"} {
			*calls = nil

			out, err := runCommand(t, "text", parent, command, "fusaka-devnet-3")
			require.NoError(t, err, command)
			assert.Equal(t, []recordedOperation{{id: "network.get", args: map[string]any{"network": "fusaka-devnet-3"}}}, *calls, command)

			for _, text := range want {
				assert.Contains(t, out, text, "%s %s", parent, command)
			}
		}
	}

	out, err := runCommand(t, "text", "networks", "forks", "fusaka-devnet-3")
	require.NoError(t, err)
	assert.Less(t, strings.Index(out, "deneb"), strings.Index(out, "electra"), "forks are ordered by activation")
	assert.Less(t, strings.Index(out, "electra"), strings.Index(out, "fulu"), "a far-future epoch sorts last")
}

func setNetworksDevnetsOnly(t *testing.T, value bool) {
	t.Helper()

	original := networksDevnetsOnly
	networksDevnetsOnly = value
	t.Cleanup(func() { networksDevnetsOnly = original })
}
