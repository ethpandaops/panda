package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/types"
)

func TestEthNodeListOperationsReturnUnavailableWhenEthNodeUnavailable(t *testing.T) {
	t.Parallel()

	for _, operationID := range []string{"ethnode.list_networks"} {
		t.Run(operationID, func(t *testing.T) {
			t.Parallel()

			transport := &recordingTransport{}
			svc := newEthNodeOperationService(t, false, transport)
			rec := httptest.NewRecorder()

			handled := serveAsOperator(svc, operationID, rec, newEthNodeOpRequest(t))
			require.True(t, handled)
			require.Equal(t, http.StatusServiceUnavailable, rec.Code)
			assert.Nil(t, transport.last)
		})
	}
}

func TestEthNodeListNetworksRequiresCartographoorWhenEthNodeAvailable(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{}
	svc := newEthNodeOperationService(t, true, transport)
	rec := httptest.NewRecorder()

	handled := serveAsOperator(svc, "ethnode.list_networks", rec, newEthNodeOpRequest(t))
	require.True(t, handled)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Nil(t, transport.last)
}

func TestEthNodeListNetworksListsActiveNetworksByName(t *testing.T) {
	t.Parallel()

	svc := newEthNodeOperationService(t, true, &recordingTransport{})
	svc.cartographoorClient = tracoorOperationCartographoor{networks: map[string]discovery.Network{"hoodi": {}, "fusaka-devnet-3": {}, "mainnet": {}}}

	_, data, err := executeAsOperator(t, svc, operations.EthNodeListNetworks.ID, nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{"networks":[{"name":"fusaka-devnet-3"},{"name":"hoodi"},{"name":"mainnet"}]}`, string(data))
}

type nodeAnswer struct {
	status int
	file   string
	body   string
}

type recordedNode struct {
	t       *testing.T
	answers map[string]nodeAnswer

	mu    sync.Mutex
	calls []string
}

func newRecordedNode(t *testing.T, answers map[string]nodeAnswer) *recordedNode {
	return &recordedNode{t: t, answers: answers}
}

func (n *recordedNode) RoundTrip(req *http.Request) (*http.Response, error) {
	key := strings.TrimPrefix(req.URL.EscapedPath(), "/beacon/hoodi/lb")

	if strings.HasPrefix(req.URL.Path, "/execution/") {
		var call struct {
			Method string `json:"method"`
			Params []any  `json:"params"`
		}

		if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
			return nil, err
		}

		key = call.Method
		if call.Method == "eth_getBlockByNumber" {
			key += " " + call.Params[0].(string)
			if call.Params[1] == true {
				key += " full"
			}
		}
	}

	n.mu.Lock()
	n.calls = append(n.calls, key)
	n.mu.Unlock()

	answer, ok := n.answers[key]
	if !ok {
		answer = nodeAnswer{status: http.StatusNotFound, body: `{"code":404,"message":"no recording for ` + key + `"}`}
	}

	body := []byte(answer.body)
	if answer.file != "" {
		body = recorded(n.t, answer.file)
	}

	return &http.Response{
		StatusCode: max(answer.status, http.StatusOK),
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(body)),
		Request:    req,
	}, nil
}

func (n *recordedNode) take() []string {
	n.mu.Lock()
	defer n.mu.Unlock()

	calls := n.calls
	n.calls = nil

	return calls
}

var hoodiNodeRecordings = map[string]nodeAnswer{
	"/eth/v1/node/syncing":                                 {file: "beacon_hoodi_node_syncing.json"},
	"/eth/v1/node/version":                                 {file: "beacon_hoodi_node_version.json"},
	"/eth/v1/node/peer_count":                              {file: "beacon_hoodi_node_peer_count.json"},
	"/eth/v1/node/peers":                                   {file: "beacon_hoodi_node_peers.json"},
	"/eth/v1/beacon/headers/head":                          {file: "beacon_hoodi_header_head.json"},
	"/eth/v1/beacon/states/head/finality_checkpoints":      {file: "beacon_hoodi_finality_checkpoints_head.json"},
	"/eth/v1/config/spec":                                  {file: "beacon_hoodi_config_spec.json"},
	"/eth/v1/config/fork_schedule":                         {file: "beacon_hoodi_fork_schedule.json"},
	"/eth/v1/config/deposit_contract":                      {file: "beacon_hoodi_deposit_contract.json"},
	"/eth/v1/beacon/headers/0x" + strings.Repeat("ab", 32): {status: http.StatusNotFound, file: "beacon_hoodi_header_unknown.json"},
	"eth_blockNumber":                                      {file: "execution_hoodi_eth_blockNumber.json"},
	"eth_chainId":                                          {file: "execution_hoodi_eth_chainId.json"},
	"net_peerCount":                                        {file: "execution_hoodi_net_peerCount.json"},
	"eth_syncing":                                          {file: "execution_hoodi_eth_syncing.json"},
	"web3_clientVersion":                                   {file: "execution_hoodi_web3_clientVersion.json"},
	"eth_getBalance":                                       {file: "execution_hoodi_eth_getBalance.json"},
	"eth_getBlockByNumber 0x4097f9":                        {file: "execution_hoodi_eth_getBlockByNumber_hashes.json"},
	"eth_getBlockByNumber 0x4097f9 full":                   {file: "execution_hoodi_eth_getBlockByNumber_full.json"},
	"eth_getBlockByNumber 0xffffffff":                      {file: "execution_hoodi_eth_getBlockByNumber_unknown.json"},
}

func hoodiNodeService(t *testing.T, answers map[string]nodeAnswer) (*service, *recordedNode) {
	t.Helper()

	node := newRecordedNode(t, answers)

	return newEthNodeOperationService(t, true, node), node
}

func readStrict[R any](t *testing.T, data []byte) R {
	t.Helper()

	var result R

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	require.NoError(t, decoder.Decode(&result), "%s", data)

	return result
}

func TestEthNodeBeaconReadsDecodeRecordedHoodiAnswersWhole(t *testing.T) {
	t.Parallel()

	svc, _ := hoodiNodeService(t, hoodiNodeRecordings)
	node := map[string]any{"network": "hoodi", "instance": "lb"}

	for id, recording := range map[string]string{
		operations.EthNodeGetNodeSyncing.ID:         "beacon_hoodi_node_syncing.json",
		operations.EthNodeGetNodeVersion.ID:         "beacon_hoodi_node_version.json",
		operations.EthNodeGetPeerCount.ID:           "beacon_hoodi_node_peer_count.json",
		operations.EthNodeGetPeers.ID:               "beacon_hoodi_node_peers.json",
		operations.EthNodeGetBeaconHeaders.ID:       "beacon_hoodi_header_head.json",
		operations.EthNodeGetFinalityCheckpoints.ID: "beacon_hoodi_finality_checkpoints_head.json",
		operations.EthNodeGetConfigSpec.ID:          "beacon_hoodi_config_spec.json",
		operations.EthNodeGetForkSchedule.ID:        "beacon_hoodi_fork_schedule.json",
		operations.EthNodeGetDepositContract.ID:     "beacon_hoodi_deposit_contract.json",
	} {
		media, data, err := executeAsOperator(t, svc, id, node)
		require.NoError(t, err, id)
		assert.Equal(t, "application/json", media.ContentType, id)
		assert.JSONEq(t, string(recorded(t, recording)), string(data), "%s keeps every field the beacon node sent", id)
	}

	_, data, err := executeAsOperator(t, svc, operations.EthNodeGetNodeSyncing.ID, node)
	require.NoError(t, err)

	syncing := readStrict[operations.BeaconNodeSyncing](t, data)
	assert.Equal(t, "4610530", syncing.Data.HeadSlot)
	assert.False(t, syncing.Data.IsSyncing)
	require.NotNil(t, syncing.Data.IsOptimistic)
	assert.True(t, *syncing.Data.IsOptimistic)

	_, data, err = executeAsOperator(t, svc, operations.EthNodeGetPeers.ID, node)
	require.NoError(t, err)

	peers := readStrict[operations.BeaconPeers](t, data)
	require.Len(t, peers.Data, 3)
	assert.Nil(t, peers.Data[1].ENR, "a peer the node has no ENR for keeps enr null")
	assert.Equal(t, uint64(711), peers.Meta.Count)

	_, data, err = executeAsOperator(t, svc, operations.EthNodeGetConfigSpec.ID, node)
	require.NoError(t, err)

	spec := readStrict[operations.BeaconConfigSpec](t, data)
	assert.JSONEq(t, `"32"`, string(spec.Data["SLOTS_PER_EPOCH"]))
	assert.JSONEq(t, `[{"EPOCH":"52480","MAX_BLOBS_PER_BLOCK":"15"},{"EPOCH":"54016","MAX_BLOBS_PER_BLOCK":"21"}]`, string(spec.Data["BLOB_SCHEDULE"]))
}

func TestEthNodeBeaconReadsRefuseAnswersTheBeaconAPIDoesNotDescribe(t *testing.T) {
	t.Parallel()

	syncing := string(recorded(t, "beacon_hoodi_node_syncing.json"))
	header := string(recorded(t, "beacon_hoodi_header_head.json"))

	for name, answer := range map[string]struct {
		id   string
		path string
		body string
	}{
		"a renamed field":          {operations.EthNodeGetNodeSyncing.ID, "/eth/v1/node/syncing", strings.Replace(syncing, `"head_slot"`, `"headSlot"`, 1)},
		"no data envelope":         {operations.EthNodeGetNodeSyncing.ID, "/eth/v1/node/syncing", `{"head_slot":"1","sync_distance":"0","is_syncing":false}`},
		"a nested field missing":   {operations.EthNodeGetBeaconHeaders.ID, "/eth/v1/beacon/headers/head", strings.Replace(header, `"proposer_index":"861860",`, "", 1)},
		"a number of another type": {operations.EthNodeGetNodeSyncing.ID, "/eth/v1/node/syncing", strings.Replace(syncing, `"is_syncing":false`, `"is_syncing":"false"`, 1)},
		"null":                     {operations.EthNodeGetNodeVersion.ID, "/eth/v1/node/version", `null`},
		"not JSON":                 {operations.EthNodeGetNodeVersion.ID, "/eth/v1/node/version", `<html>bad gateway</html>`},
	} {
		svc, _ := hoodiNodeService(t, map[string]nodeAnswer{answer.path: {body: answer.body}})

		_, _, err := executeAsOperator(t, svc, answer.id, map[string]any{"network": "hoodi", "instance": "lb"})
		assert.Equal(t, http.StatusBadGateway, resultStatus(operations.Media{}, err), "%s: %v", name, err)
	}
}

func TestEthNodeBeaconHeaderPassesTheNodesNotFoundThrough(t *testing.T) {
	t.Parallel()

	svc, _ := hoodiNodeService(t, hoodiNodeRecordings)

	_, _, err := executeAsOperator(t, svc, operations.EthNodeGetBeaconHeaders.ID, map[string]any{
		"network": "hoodi", "instance": "lb", "slot": "0x" + strings.Repeat("ab", 32),
	})
	require.Error(t, err)
	assert.Equal(t, http.StatusNotFound, resultStatus(operations.Media{}, err))
	assert.Contains(t, err.Error(), "NOT_FOUND: beacon block with root")
}

func TestEthNodeExecutionReadsDecodeRecordedHoodiAnswers(t *testing.T) {
	t.Parallel()

	svc, _ := hoodiNodeService(t, hoodiNodeRecordings)
	node := map[string]any{"network": "hoodi", "instance": "lb"}

	for id, want := range map[string]string{
		operations.EthNodeEthBlockNumber.ID:    `{"hex":"0x40982e","block_number":4233262}`,
		operations.EthNodeEthChainID.ID:        `{"hex":"0x88bb0","chain_id":560048}`,
		operations.EthNodeNetPeerCount.ID:      `{"hex":"0x1e","peer_count":30}`,
		operations.EthNodeEthSyncing.ID:        `false`,
		operations.EthNodeWeb3ClientVersion.ID: `{"version":"Geth/v1.17.11-stable-8f1cb155/linux-amd64/go1.25.14"}`,
	} {
		_, data, err := executeAsOperator(t, svc, id, node)
		require.NoError(t, err, id)
		assert.JSONEq(t, want, string(data), id)
	}

	for _, full := range []bool{false, true} {
		recording := "execution_hoodi_eth_getBlockByNumber_hashes.json"
		if full {
			recording = "execution_hoodi_eth_getBlockByNumber_full.json"
		}

		_, data, err := executeAsOperator(t, svc, operations.EthNodeEthGetBlockByNumber.ID, map[string]any{
			"network": "hoodi", "instance": "lb", "block": "0x4097f9", "full_tx": full,
		})
		require.NoError(t, err)

		var answer struct {
			Result json.RawMessage `json:"result"`
		}
		require.NoError(t, json.Unmarshal(recorded(t, recording), &answer))
		assert.JSONEq(t, string(answer.Result), string(data), "full_tx=%v keeps every field Geth sent", full)

		block := readStrict[operations.ExecutionBlock](t, data)
		assert.Equal(t, "0x4097f9", block.Number)
		require.Len(t, block.Transactions, 7)
		assert.Equal(t, !full, block.Transactions[0].HashOnly)
		require.NotNil(t, block.SlotNumber)
		assert.Equal(t, "0x4659e4", *block.SlotNumber)

		if full {
			assert.Equal(t, "0x3", block.Transactions[3].Type)
			require.NotNil(t, block.Transactions[3].BlobVersionedHashes)
			assert.NotEmpty(t, *block.Transactions[3].BlobVersionedHashes)
		}
	}

	_, _, err := executeAsOperator(t, svc, operations.EthNodeEthGetBlockByNumber.ID, map[string]any{"network": "hoodi", "instance": "lb", "block": "0xffffffff"})
	assert.Equal(t, http.StatusNotFound, resultStatus(operations.Media{}, err), "a block the node does not have, answered as result null")
}

func TestEthNodeExecutionReadsRefuseResultsTheSpecDoesNotDescribe(t *testing.T) {
	t.Parallel()

	syncingProgress := `{"jsonrpc":"2.0","id":1,"result":{"startingBlock":"0x0","currentBlock":"0x1f","highestBlock":"0x4097f9","syncedAccounts":"0x5"}}`

	svc, _ := hoodiNodeService(t, map[string]nodeAnswer{"eth_syncing": {body: syncingProgress}})

	_, data, err := executeAsOperator(t, svc, operations.EthNodeEthSyncing.ID, map[string]any{"network": "hoodi", "instance": "lb"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"startingBlock":"0x0","currentBlock":"0x1f","highestBlock":"0x4097f9"}`, string(data))

	syncing := readStrict[operations.EthSyncing](t, data)
	assert.True(t, syncing.Syncing)

	for name, answer := range map[string]struct {
		id     string
		method string
		body   string
	}{
		"syncing true":            {operations.EthNodeEthSyncing.ID, "eth_syncing", `{"jsonrpc":"2.0","id":1,"result":true}`},
		"syncing without blocks":  {operations.EthNodeEthSyncing.ID, "eth_syncing", `{"jsonrpc":"2.0","id":1,"result":{"currentBlock":"0x1"}}`},
		"a decimal quantity":      {operations.EthNodeEthBlockNumber.ID, "eth_blockNumber", `{"jsonrpc":"2.0","id":1,"result":"4233208"}`},
		"an empty quantity":       {operations.EthNodeEthChainID.ID, "eth_chainId", `{"jsonrpc":"2.0","id":1,"result":"0x"}`},
		"a quantity over 64 bits": {operations.EthNodeNetPeerCount.ID, "net_peerCount", `{"jsonrpc":"2.0","id":1,"result":"0x10000000000000000"}`},
		"a number, not a string":  {operations.EthNodeEthBlockNumber.ID, "eth_blockNumber", `{"jsonrpc":"2.0","id":1,"result":16}`},
		"no result":               {operations.EthNodeWeb3ClientVersion.ID, "web3_clientVersion", `{"jsonrpc":"2.0","id":1}`},
		"a JSON-RPC error":        {operations.EthNodeWeb3ClientVersion.ID, "web3_clientVersion", `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"the method web3_clientVersion does not exist"}}`},
		"a block without a hash":  {operations.EthNodeEthGetBlockByNumber.ID, "eth_getBlockByNumber latest", strings.Replace(string(recorded(t, "execution_hoodi_eth_getBlockByNumber_hashes.json")), `"hash"`, `"blockHash"`, 1)},
	} {
		svc, _ := hoodiNodeService(t, map[string]nodeAnswer{answer.method: {body: answer.body}})

		_, _, err := executeAsOperator(t, svc, answer.id, map[string]any{"network": "hoodi", "instance": "lb"})
		assert.Equal(t, http.StatusBadGateway, resultStatus(operations.Media{}, err), "%s: %v", name, err)
	}
}

func TestEthNodeHealthReportsOnlyHealthStatuses(t *testing.T) {
	t.Parallel()

	for status, want := range map[int]int{
		http.StatusOK:                 http.StatusOK,
		http.StatusPartialContent:     http.StatusOK,
		http.StatusServiceUnavailable: http.StatusOK,
		http.StatusNotFound:           http.StatusNotFound,
		http.StatusNoContent:          http.StatusBadGateway,
	} {
		svc, _ := hoodiNodeService(t, map[string]nodeAnswer{"/eth/v1/node/health": {status: status}})

		media, data, err := executeAsOperator(t, svc, operations.EthNodeGetNodeHealth.ID, map[string]any{"network": "hoodi", "instance": "lb"})
		assert.Equal(t, want, resultStatus(media, err), "node answered %d", status)

		if want == http.StatusOK {
			assert.JSONEq(t, `{"status_code":`+strconv.Itoa(status)+`}`, string(data))
		}
	}
}

func TestEthNodeRawReadsPassTheNodesAnswerThrough(t *testing.T) {
	t.Parallel()

	svc, node := hoodiNodeService(t, hoodiNodeRecordings)

	media, data, err := executeAsOperator(t, svc, operations.EthNodeBeaconGet.ID, map[string]any{
		"network": "hoodi", "instance": "lb", "path": "eth/v1/node/version",
	})
	require.NoError(t, err)
	assert.Equal(t, "application/json", media.ContentType)
	assert.Equal(t, recorded(t, "beacon_hoodi_node_version.json"), data)

	media, data, err = executeAsOperator(t, svc, operations.EthNodeExecutionRPC.ID, map[string]any{
		"network": "hoodi", "instance": "lb", "method": "eth_getBalance", "params": []any{"0x00000000219ab540356cbb839cbe05303d7705fa", "latest"},
	})
	require.NoError(t, err)
	assert.Equal(t, "application/json", media.ContentType)
	assert.Equal(t, recorded(t, "execution_hoodi_eth_getBalance.json"), data)

	assert.Equal(t, []string{"/eth/v1/node/version", "eth_getBalance"}, node.take())
}

func TestEthNodeArgumentsAreCheckedBeforeTheNodeIsCalled(t *testing.T) {
	t.Parallel()

	svc, node := hoodiNodeService(t, hoodiNodeRecordings)

	for _, call := range []struct {
		id   string
		args map[string]any
	}{
		{operations.EthNodeGetNodeSyncing.ID, map[string]any{"network": "hoodi"}},
		{operations.EthNodeGetNodeSyncing.ID, map[string]any{"network": "Hoodi", "instance": "lb"}},
		{operations.EthNodeGetNodeSyncing.ID, map[string]any{"network": "hoodi", "instance": "lb/../x"}},
		{operations.EthNodeGetNodeSyncing.ID, map[string]any{"network": "hoodi", "instance": "lb", "path": "/eth/v1/node/identity"}},
		{operations.EthNodeGetFinalityCheckpoints.ID, map[string]any{"network": "hoodi", "instance": "lb", "state_id": "abc/def?x=1"}},
		{operations.EthNodeGetBeaconHeaders.ID, map[string]any{"network": "hoodi", "instance": "lb", "slot": "head/../../eth/v1/node/identity"}},
		{operations.EthNodeGetBeaconHeaders.ID, map[string]any{"network": "hoodi", "instance": "lb", "slot": 12}},
		{operations.EthNodeEthGetBlockByNumber.ID, map[string]any{"network": "hoodi", "instance": "lb", "block": "4233208"}},
		{operations.EthNodeEthGetBlockByNumber.ID, map[string]any{"network": "hoodi", "instance": "lb", "full_tx": "true"}},
		{operations.EthNodeExecutionRPC.ID, map[string]any{"network": "hoodi", "instance": "lb", "method": "eth_getBalance", "params": "0x00"}},
		{operations.EthNodeBeaconGet.ID, map[string]any{"network": "hoodi", "instance": "lb"}},
		{operations.EthNodeListNetworks.ID, map[string]any{"network": "hoodi"}},
	} {
		_, _, err := executeAsOperator(t, svc, call.id, call.args)
		assert.Equal(t, http.StatusBadRequest, resultStatus(operations.Media{}, err), "%s %v: %v", call.id, call.args, err)
	}

	assert.Empty(t, node.take(), "refused arguments never reach the node")

	for _, call := range []struct {
		id   string
		args map[string]any
		path string
	}{
		{operations.EthNodeGetFinalityCheckpoints.ID, map[string]any{"network": "hoodi", "instance": "lb"}, "/eth/v1/beacon/states/head/finality_checkpoints"},
		{operations.EthNodeGetBeaconHeaders.ID, map[string]any{"network": "hoodi", "instance": "lb"}, "/eth/v1/beacon/headers/head"},
		{operations.EthNodeGetBeaconHeaders.ID, map[string]any{"network": "hoodi", "instance": "lb", "slot": "0x" + strings.Repeat("ab", 32)}, "/eth/v1/beacon/headers/0x" + strings.Repeat("ab", 32)},
	} {
		_, _, _ = executeAsOperator(t, svc, call.id, call.args)
		assert.Equal(t, []string{call.path}, node.take(), "%s %v", call.id, call.args)
	}
}

func TestEthNodeBlockArgumentsReachTheNodeAsJSONRPCParams(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{"jsonrpc":"2.0","id":1,"result":null}`, contentType: "application/json"}
	svc := newEthNodeOperationService(t, true, transport)

	for _, call := range []struct {
		args   map[string]any
		params string
	}{
		{map[string]any{"network": "hoodi", "instance": "lb"}, `["latest",false]`},
		{map[string]any{"network": "hoodi", "instance": "lb", "block": "finalized", "full_tx": true}, `["finalized",true]`},
	} {
		_, _, err := executeAsOperator(t, svc, operations.EthNodeEthGetBlockByNumber.ID, call.args)
		assert.Equal(t, http.StatusNotFound, resultStatus(operations.Media{}, err))

		var sent struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		require.NoError(t, json.Unmarshal(transport.lastBody, &sent))
		assert.Equal(t, "eth_getBlockByNumber", sent.Method)
		assert.JSONEq(t, call.params, string(sent.Params))
		assert.Equal(t, "/execution/hoodi/lb/", transport.last.URL.Path)
	}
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

	body, err := json.Marshal(operations.Request{})
	require.NoError(t, err)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/runtime/operations/ethnode",
		io.NopCloser(bytes.NewReader(body)),
	)
	req.Header.Set("Content-Type", "application/json")

	return req
}

func TestEthNodeKeepsTheNullsAndGapsNodesLegitimatelySend(t *testing.T) {
	t.Parallel()

	var full struct {
		Result map[string]any `json:"result"`
	}
	require.NoError(t, json.Unmarshal(recorded(t, "execution_hoodi_eth_getBlockByNumber_full.json"), &full))

	frame := map[string]any{
		"hash": "0x" + strings.Repeat("6f", 32), "type": "0x6", "from": "0xae13d937a042aed48eb67efa935972b188578977", "nonce": "0x1",
		"blockHash": full.Result["hash"], "blockNumber": full.Result["number"], "transactionIndex": "0x7", "chainId": "0x88bb0",
	}
	full.Result["transactions"] = append(full.Result["transactions"].([]any), frame)
	withFrame, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": full.Result})
	require.NoError(t, err)

	peers := strings.Replace(string(recorded(t, "beacon_hoodi_node_peers.json")), `"direction":"outbound"`, `"direction":null`, 1)

	svc, _ := hoodiNodeService(t, map[string]nodeAnswer{
		"eth_getBlockByNumber pending":       {file: "execution_hoodi_eth_getBlockByNumber_pending.json"},
		"eth_getBlockByNumber 0x4097f9 full": {body: string(withFrame)},
		"/eth/v1/node/peers":                 {body: peers},
	})

	_, data, err := executeAsOperator(t, svc, operations.EthNodeEthGetBlockByNumber.ID, map[string]any{"network": "hoodi", "instance": "lb", "block": "pending"})
	require.NoError(t, err, "Geth sends hash, nonce and miner as null for a pending block")

	var pending struct {
		Result json.RawMessage `json:"result"`
	}
	require.NoError(t, json.Unmarshal(recorded(t, "execution_hoodi_eth_getBlockByNumber_pending.json"), &pending))
	assert.JSONEq(t, string(pending.Result), string(data))

	_, data, err = executeAsOperator(t, svc, operations.EthNodeEthGetBlockByNumber.ID, map[string]any{"network": "hoodi", "instance": "lb", "block": "0x4097f9", "full_tx": true})
	require.NoError(t, err, "an EIP-8141 frame transaction has no gas, value or input")

	block := readStrict[operations.ExecutionBlock](t, data)
	require.Len(t, block.Transactions, 8)
	assert.Equal(t, "0x6", block.Transactions[7].Type)

	_, data, err = executeAsOperator(t, svc, operations.EthNodeGetPeers.ID, map[string]any{"network": "hoodi", "instance": "lb"})
	require.NoError(t, err)
	assert.JSONEq(t, peers, string(data), "Lodestar sends direction null for a peer without a connection")
}
