package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

const (
	hoodiSyncing     = `{"data":{"el_offline":false,"head_slot":"4610530","is_optimistic":true,"is_syncing":false,"sync_distance":"0"}}`
	hoodiPeerCount   = `{"data":{"connected":"199","connecting":"0","disconnected":"532","disconnecting":"0"}}`
	hoodiBeaconHead  = `{"execution_optimistic":false,"finalized":false,"data":{"root":"0xbd05","canonical":true,"header":{"message":{"slot":"4610530","proposer_index":"861860","parent_root":"0x3bc4","state_root":"0xfdfe","body_root":"0x1088"},"signature":"0x83ed"}}}`
	hoodiFinality    = `{"execution_optimistic":false,"finalized":false,"data":{"previous_justified":{"epoch":"144077","root":"0x9f47"},"current_justified":{"epoch":"144078","root":"0xec0f"},"finalized":{"epoch":"144077","root":"0x9f47"}}}`
	hoodiConfigSpec  = `{"data":{"SLOTS_PER_EPOCH":"32","BLOB_SCHEDULE":[{"EPOCH":"52480","MAX_BLOBS_PER_BLOCK":"15"}]}}`
	hoodiForks       = `{"data":[{"previous_version":"0x60000910","current_version":"0x70000910","epoch":"50688"}]}`
	hoodiExecBlock   = `{"number":"0x4097f9","hash":"0x2447","parentHash":"0x1111","nonce":"0x0000000000000000","sha3Uncles":"0x1dcc","logsBloom":"0x00","transactionsRoot":"0x01","stateRoot":"0x02","receiptsRoot":"0x03","miner":"0x04","difficulty":"0x0","extraData":"0x","size":"0xae1","gasLimit":"0xbebc200","gasUsed":"0x42c98","timestamp":"0x6942c4f4","mixHash":"0x05","baseFeePerGas":"0x40714e94","transactions":["0xaa","0xbb"],"uncles":[]}`
	hoodiExecBalance = `{"jsonrpc":"2.0","id":1,"result":"0x10e96f85d737c5e3f38c00"}`
)

func TestEthNodeCommandsCallTheirOperationsAndRenderTheResult(t *testing.T) {
	t.Cleanup(func() { ethNodeBlockFullTx = false })

	calls := operationServer(t, map[string]operationAnswer{
		operations.EthNodeListNetworks.ID:           {contentType: "application/json", body: `{"networks":[{"name":"hoodi"},{"name":"mainnet"}]}`},
		operations.EthNodeGetNodeSyncing.ID:         {contentType: "application/json", body: hoodiSyncing},
		operations.EthNodeGetPeerCount.ID:           {contentType: "application/json", body: hoodiPeerCount},
		operations.EthNodeGetBeaconHeaders.ID:       {contentType: "application/json", body: hoodiBeaconHead},
		operations.EthNodeGetFinalityCheckpoints.ID: {contentType: "application/json", body: hoodiFinality},
		operations.EthNodeGetConfigSpec.ID:          {contentType: "application/json", body: hoodiConfigSpec},
		operations.EthNodeGetForkSchedule.ID:        {contentType: "application/json", body: hoodiForks},
		operations.EthNodeGetNodeHealth.ID:          {contentType: "application/json", body: `{"status_code":206}`},
		operations.EthNodeEthBlockNumber.ID:         {contentType: "application/json", body: `{"hex":"0x40982e","block_number":4233262}`},
		operations.EthNodeEthChainID.ID:             {contentType: "application/json", body: `{"hex":"0x88bb0","chain_id":560048}`},
		operations.EthNodeNetPeerCount.ID:           {contentType: "application/json", body: `{"hex":"0x1e","peer_count":30}`},
		operations.EthNodeEthSyncing.ID:             {contentType: "application/json", body: `{"startingBlock":"0x0","currentBlock":"0x1f","highestBlock":"0x20"}`},
		operations.EthNodeEthGetBlockByNumber.ID:    {contentType: "application/json", body: hoodiExecBlock},
		operations.EthNodeBeaconGet.ID:              {contentType: "application/json", body: `{"data":{"peer_id":"16Uiu2"}}`},
		operations.EthNodeExecutionRPC.ID:           {contentType: "application/json", body: hoodiExecBalance},
	})

	node := map[string]any{"network": "hoodi", "instance": "lb"}
	with := func(extra map[string]any) map[string]any {
		args := map[string]any{"network": "hoodi", "instance": "lb"}
		for k, v := range extra {
			args[k] = v
		}

		return args
	}

	for _, run := range []struct {
		args []string
		op   string
		sent map[string]any
		want []string
	}{
		{[]string{"networks"}, operations.EthNodeListNetworks.ID, map[string]any{}, []string{"hoodi\nmainnet\n"}},
		{[]string{"syncing", "hoodi", "lb"}, operations.EthNodeGetNodeSyncing.ID, node, []string{"4610530", "Is optimistic:", "true"}},
		{[]string{"peers", "hoodi", "lb"}, operations.EthNodeGetPeerCount.ID, node, []string{"Connected:", "199", "Total:", "731"}},
		{[]string{"header", "hoodi", "lb", "finalized"}, operations.EthNodeGetBeaconHeaders.ID, with(map[string]any{"slot": "finalized"}), []string{"861860", "0xbd05", "0x3bc4"}},
		{[]string{"finality", "hoodi", "lb"}, operations.EthNodeGetFinalityCheckpoints.ID, node, []string{"epoch 144077 (root: 0x9f47)", "epoch 144078"}},
		{[]string{"finality", "hoodi", "lb", "justified"}, operations.EthNodeGetFinalityCheckpoints.ID, with(map[string]any{"state_id": "justified"}), nil},
		{[]string{"config-spec", "hoodi", "lb"}, operations.EthNodeGetConfigSpec.ID, node, []string{"SLOTS_PER_EPOCH:", "32", `[{"EPOCH":"52480","MAX_BLOBS_PER_BLOCK":"15"}]`}},
		{[]string{"fork-schedule", "hoodi", "lb"}, operations.EthNodeGetForkSchedule.ID, node, []string{"50688", "0x70000910"}},
		{[]string{"health", "hoodi", "lb"}, operations.EthNodeGetNodeHealth.ID, node, []string{"Syncing (206)"}},
		{[]string{"block-number", "hoodi", "lb"}, operations.EthNodeEthBlockNumber.ID, node, []string{"4233262\n"}},
		{[]string{"chain-id", "hoodi", "lb"}, operations.EthNodeEthChainID.ID, node, []string{"560048\n"}},
		{[]string{"exec-peers", "hoodi", "lb"}, operations.EthNodeNetPeerCount.ID, node, []string{"30\n"}},
		{[]string{"exec-syncing", "hoodi", "lb"}, operations.EthNodeEthSyncing.ID, node, []string{"Current block:", "31", "Highest block:", "32"}},
		{[]string{"block", "hoodi", "lb", "0x4097f9"}, operations.EthNodeEthGetBlockByNumber.ID, with(map[string]any{"block": "0x4097f9"}), []string{"4233209", "Gas used:", "273560", "Transactions:", "2"}},
		{[]string{"block", "hoodi", "lb", "--full-tx"}, operations.EthNodeEthGetBlockByNumber.ID, with(map[string]any{"full_tx": true}), nil},
		{[]string{"beacon-get", "hoodi", "lb", "/eth/v1/node/identity"}, operations.EthNodeBeaconGet.ID, with(map[string]any{"path": "/eth/v1/node/identity"}), []string{"\"peer_id\": \"16Uiu2\""}},
		{[]string{"exec-rpc", "hoodi", "lb", "eth_getBalance", `["0x00", "latest"]`}, operations.EthNodeExecutionRPC.ID, with(map[string]any{"method": "eth_getBalance", "params": []any{"0x00", "latest"}}), []string{"0x10e96f85d737c5e3f38c00\n"}},
	} {
		*calls = nil

		out, err := runCommand(t, "text", append([]string{"ethnode"}, run.args...)...)
		require.NoError(t, err, run.args)
		assert.Equal(t, []recordedOperation{{id: run.op, args: run.sent}}, *calls, run.args)

		for _, want := range run.want {
			assert.Contains(t, out, want, run.args)
		}
	}

	out, err := runCommand(t, "json", "ethnode", "syncing", "hoodi", "lb")
	require.NoError(t, err)
	assert.JSONEq(t, hoodiSyncing, out, "--json prints the Beacon API answer, so jq .data.head_slot keeps working")

	out, err = runCommand(t, "json", "ethnode", "exec-rpc", "hoodi", "lb", "eth_getBalance")
	require.NoError(t, err)
	assert.JSONEq(t, hoodiExecBalance, out, "--json prints the whole JSON-RPC answer, so jq .result keeps working")

	_, err = runCommand(t, "text", "ethnode", "exec-rpc", "hoodi", "lb", "eth_getBalance", `{"not":"an array"}`)
	assert.Error(t, err)
}

func TestEthNodeVersionReadsBothClients(t *testing.T) {
	calls := operationServer(t, map[string]operationAnswer{
		operations.EthNodeGetNodeVersion.ID:    {contentType: "application/json", body: `{"data":{"version":"Lighthouse/v8.4.0-rc.2-2ffb26d/x86_64-linux"}}`},
		operations.EthNodeWeb3ClientVersion.ID: {contentType: "application/json", body: `{"version":"Geth/v1.17.11-stable-8f1cb155/linux-amd64/go1.25.14"}`},
	})

	out, err := runCommand(t, "text", "ethnode", "version", "hoodi", "lb")
	require.NoError(t, err)
	assert.Equal(t, "CL: Lighthouse/v8.4.0-rc.2-2ffb26d/x86_64-linux\nEL: Geth/v1.17.11-stable-8f1cb155/linux-amd64/go1.25.14\n", out)

	node := map[string]any{"network": "hoodi", "instance": "lb"}
	assert.Equal(t, []recordedOperation{
		{id: operations.EthNodeGetNodeVersion.ID, args: node},
		{id: operations.EthNodeWeb3ClientVersion.ID, args: node},
	}, *calls)

	out, err = runCommand(t, "json", "ethnode", "version", "hoodi", "lb")
	require.NoError(t, err)
	assert.JSONEq(t, `{"beacon":{"data":{"version":"Lighthouse/v8.4.0-rc.2-2ffb26d/x86_64-linux"}},"execution":{"version":"Geth/v1.17.11-stable-8f1cb155/linux-amd64/go1.25.14"}}`, out)
}
