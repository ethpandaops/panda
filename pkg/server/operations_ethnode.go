package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
)

var ethnodeSegmentPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$|^[a-z0-9]$`)

func (s *service) ethNodeBindings() []operations.Binding {
	return []operations.Binding{
		bindHandler(operations.EthNodeListDatasources, s.handleEthNodeListDatasources),
		operations.Bind(operations.EthNodeListNetworks, s.ethNodeListNetworks),
		operations.Bind(operations.EthNodeBeaconGet, s.ethNodeBeaconGet),
		operations.Bind(operations.EthNodeBeaconPost, s.ethNodeBeaconPost),
		operations.Bind(operations.EthNodeExecutionRPC, s.ethNodeExecutionCall),
		bindBeaconGet(s, operations.EthNodeGetNodeVersion, "/eth/v1/node/version"),
		bindBeaconGet(s, operations.EthNodeGetNodeSyncing, "/eth/v1/node/syncing"),
		bindBeaconGet(s, operations.EthNodeGetPeers, "/eth/v1/node/peers"),
		bindBeaconGet(s, operations.EthNodeGetPeerCount, "/eth/v1/node/peer_count"),
		operations.Bind(operations.EthNodeGetBeaconHeaders, s.ethNodeBeaconHeader),
		operations.Bind(operations.EthNodeGetFinalityCheckpoints, s.ethNodeFinalityCheckpoints),
		bindBeaconGet(s, operations.EthNodeGetConfigSpec, "/eth/v1/config/spec"),
		bindBeaconGet(s, operations.EthNodeGetForkSchedule, "/eth/v1/config/fork_schedule"),
		bindBeaconGet(s, operations.EthNodeGetDepositContract, "/eth/v1/config/deposit_contract"),
		operations.Bind(operations.EthNodeGetNodeHealth, s.ethNodeHealth),
		bindQuantity(s, operations.EthNodeEthBlockNumber, "eth_blockNumber", func(hex string, value uint64) operations.EthBlockNumber {
			return operations.EthBlockNumber{Hex: hex, BlockNumber: value}
		}),
		bindExecutionResult(s, operations.EthNodeEthSyncing, "eth_syncing"),
		bindQuantity(s, operations.EthNodeEthChainID, "eth_chainId", func(hex string, value uint64) operations.EthChainID {
			return operations.EthChainID{Hex: hex, ChainID: value}
		}),
		operations.Bind(operations.EthNodeEthGetBlockByNumber, s.ethNodeBlockByNumber),
		bindQuantity(s, operations.EthNodeNetPeerCount, "net_peerCount", func(hex string, value uint64) operations.NetPeerCount {
			return operations.NetPeerCount{Hex: hex, PeerCount: value}
		}),
		operations.Bind(operations.EthNodeWeb3ClientVersion, s.ethNodeWeb3ClientVersion),
	}
}

func (s *service) handleEthNodeListDatasources(w http.ResponseWriter, r *http.Request) {
	view, ok := s.ethNodeView(w, r)
	if !ok {
		return
	}

	items := make([]listItem, 0)
	for _, info := range view.ofType("ethnode") {
		items = append(items, listItem{
			Name:        info.Name,
			Description: info.Description,
			Type:        info.Type,
		})
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{"datasources": items},
	})
}

func (s *service) ethNodeListNetworks(ctx context.Context, _ operations.EthNodeListNetworksArgs) (operations.EthNodeNetworks, error) {
	networks := operations.EthNodeNetworks{Networks: []operations.EthNodeNetwork{}}

	if _, err := s.ethNodeReachable(ctx); err != nil {
		return networks, err
	}

	if s.cartographoorClient == nil {
		return networks, operations.NewError(http.StatusServiceUnavailable, "ethnode network discovery is unavailable")
	}

	for _, name := range slices.Sorted(maps.Keys(s.cartographoorClient.GetActiveNetworks())) {
		networks.Networks = append(networks.Networks, operations.EthNodeNetwork{Name: name})
	}

	return networks, nil
}

func (s *service) ethNodeView(w http.ResponseWriter, r *http.Request) (*callerView, bool) {
	view, err := s.ethNodeReachable(r.Context())
	if err != nil {
		writeOperationResult(w, operations.Media{}, err)

		return nil, false
	}

	return view, true
}

func (s *service) ethNodeReachable(ctx context.Context) (*callerView, error) {
	view, err := s.view(ctx)
	if err != nil {
		return nil, operations.NewError(http.StatusBadGateway, err.Error())
	}

	if len(view.ofType("ethnode")) == 0 {
		return nil, operations.NewError(http.StatusServiceUnavailable, "Ethnode is not enabled or no node access is available.")
	}

	return view, nil
}

func (s *service) ethNodeBeaconGet(ctx context.Context, args operations.EthNodeBeaconGetArgs) (operations.Media, error) {
	return s.ethNodeBeaconMedia(ctx, http.MethodGet, args.Network, args.Instance, args.Path, args.Params, nil)
}

func (s *service) ethNodeBeaconPost(ctx context.Context, args operations.EthNodeBeaconPostArgs) (operations.Media, error) {
	return s.ethNodeBeaconMedia(ctx, http.MethodPost, args.Network, args.Instance, args.Path, nil, args.Body)
}

func (s *service) ethNodeBeaconMedia(ctx context.Context, method, network, instance, path string, params map[string]any, body any) (operations.Media, error) {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	data, contentType, status, err := s.ethNodeBeaconRequestRaw(ctx, method, network, instance, path, params, body)
	if err != nil {
		return operations.Media{}, operations.NewError(status, err.Error())
	}

	return operations.Media{ContentType: contentType, Body: bytes.NewReader(data)}, nil
}

func (s *service) ethNodeExecutionCall(ctx context.Context, args operations.EthNodeExecutionRPCArgs) (operations.Media, error) {
	if !proxy.ReadOnlyExecutionMethod(args.Method) {
		return operations.Media{}, operations.NewError(http.StatusForbidden,
			fmt.Sprintf("%s is not a read-only JSON-RPC method; ethnode.execution_rpc only reads", args.Method))
	}

	data, contentType, status, err := s.ethNodeExecutionRPCRaw(ctx, args.Network, args.Instance, args.Method, args.Params)
	if err != nil {
		return operations.Media{}, operations.NewError(status, err.Error())
	}

	return operations.Media{ContentType: contentType, Body: bytes.NewReader(data)}, nil
}

func bindBeaconGet[R any](s *service, op *operations.Operation[operations.EthNodeArgs, R], path string) operations.Binding {
	return operations.Bind(op, func(ctx context.Context, args operations.EthNodeArgs) (R, error) {
		return beaconGet[R](ctx, s, args.Network, args.Instance, path)
	})
}

func beaconGet[R any](ctx context.Context, s *service, network, instance, path string) (R, error) {
	var result R

	data, _, status, err := s.ethNodeBeaconRequestRaw(ctx, http.MethodGet, network, instance, path, nil, nil)
	if err != nil {
		return result, operations.NewError(status, err.Error())
	}

	result, err = operations.DecodeResult[R](data)
	if err != nil {
		return result, operations.NewError(http.StatusBadGateway,
			fmt.Sprintf("the beacon node answered %s with something the Beacon API does not describe: %v", path, err))
	}

	return result, nil
}

func (s *service) ethNodeBeaconHeader(ctx context.Context, args operations.EthNodeHeaderArgs) (operations.BeaconBlockHeader, error) {
	path := "/eth/v1/beacon/headers/" + cmp.Or(args.Slot, "head")

	return beaconGet[operations.BeaconBlockHeader](ctx, s, args.Network, args.Instance, path)
}

func (s *service) ethNodeFinalityCheckpoints(ctx context.Context, args operations.EthNodeFinalityArgs) (operations.BeaconFinalityCheckpoints, error) {
	path := "/eth/v1/beacon/states/" + cmp.Or(args.StateID, "head") + "/finality_checkpoints"

	return beaconGet[operations.BeaconFinalityCheckpoints](ctx, s, args.Network, args.Instance, path)
}

func (s *service) ethNodeHealth(ctx context.Context, args operations.EthNodeArgs) (operations.BeaconNodeHealth, error) {
	body, status, _, err := s.proxyRequest(ctx, http.MethodGet, "/beacon/"+args.Network+"/"+args.Instance+"/eth/v1/node/health", nil, nil)

	switch {
	case err != nil:
		return operations.BeaconNodeHealth{}, operations.NewError(http.StatusBadGateway, err.Error())
	case status == http.StatusOK || status == http.StatusPartialContent || status == http.StatusServiceUnavailable:
		return operations.BeaconNodeHealth{StatusCode: status}, nil
	}

	message := fmt.Sprintf("the beacon node answered /eth/v1/node/health with HTTP %d, which is not a health status: %s", status, strings.TrimSpace(string(body)))
	if status < http.StatusBadRequest {
		status = http.StatusBadGateway
	}

	return operations.BeaconNodeHealth{}, operations.NewError(status, message)
}

func (s *service) executionResult(ctx context.Context, network, instance, method string, params []any) (json.RawMessage, error) {
	data, _, status, err := s.ethNodeExecutionRPCRaw(ctx, network, instance, method, params)
	if err != nil {
		return nil, operations.NewError(status, err.Error())
	}

	var answer struct {
		Result json.RawMessage `json:"result"`
	}

	if err := json.Unmarshal(data, &answer); err != nil || len(answer.Result) == 0 {
		return nil, operations.NewError(http.StatusBadGateway, fmt.Sprintf("the execution node answered %s without a JSON-RPC result", method))
	}

	return answer.Result, nil
}

func decodeExecutionResult[R any](method string, raw json.RawMessage) (R, error) {
	result, err := operations.DecodeResult[R](raw)
	if err != nil {
		return result, operations.NewError(http.StatusBadGateway,
			fmt.Sprintf("the execution node answered %s with something the JSON-RPC spec does not describe: %v", method, err))
	}

	return result, nil
}

func bindExecutionResult[R any](s *service, op *operations.Operation[operations.EthNodeArgs, R], method string) operations.Binding {
	return operations.Bind(op, func(ctx context.Context, args operations.EthNodeArgs) (R, error) {
		raw, err := s.executionResult(ctx, args.Network, args.Instance, method, nil)
		if err != nil {
			var zero R

			return zero, err
		}

		return decodeExecutionResult[R](method, raw)
	})
}

func bindQuantity[R any](s *service, op *operations.Operation[operations.EthNodeArgs, R], method string, build func(hex string, value uint64) R) operations.Binding {
	return operations.Bind(op, func(ctx context.Context, args operations.EthNodeArgs) (R, error) {
		var zero R

		raw, err := s.executionResult(ctx, args.Network, args.Instance, method, nil)
		if err != nil {
			return zero, err
		}

		hex, err := decodeExecutionResult[string](method, raw)
		if err != nil {
			return zero, err
		}

		digits, ok := strings.CutPrefix(hex, "0x")
		if !ok || digits == "" {
			return zero, operations.NewError(http.StatusBadGateway, fmt.Sprintf("the execution node answered %s with %q, which is not a 0x-prefixed hex quantity", method, hex))
		}

		value, err := parseHexUint64(digits)
		if err != nil {
			return zero, operations.NewError(http.StatusBadGateway, fmt.Sprintf("the execution node answered %s with %v", method, err))
		}

		return build(hex, value), nil
	})
}

func (s *service) ethNodeBlockByNumber(ctx context.Context, args operations.EthNodeBlockArgs) (operations.ExecutionBlock, error) {
	block := cmp.Or(args.Block, "latest")

	raw, err := s.executionResult(ctx, args.Network, args.Instance, "eth_getBlockByNumber", []any{block, args.FullTx})
	if err != nil {
		return operations.ExecutionBlock{}, err
	}

	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return operations.ExecutionBlock{}, operations.NewError(http.StatusNotFound, fmt.Sprintf("%s/%s has no block %s", args.Network, args.Instance, block))
	}

	return decodeExecutionResult[operations.ExecutionBlock]("eth_getBlockByNumber", raw)
}

func (s *service) ethNodeWeb3ClientVersion(ctx context.Context, args operations.EthNodeArgs) (operations.Web3ClientVersion, error) {
	raw, err := s.executionResult(ctx, args.Network, args.Instance, "web3_clientVersion", nil)
	if err != nil {
		return operations.Web3ClientVersion{}, err
	}

	version, err := decodeExecutionResult[string]("web3_clientVersion", raw)

	return operations.Web3ClientVersion{Version: version}, err
}

func (s *service) ethNodeBeaconRequestRaw(
	ctx context.Context,
	method, network, instance, path string,
	params map[string]any,
	body any,
) ([]byte, string, int, error) {
	values := url.Values{}
	for key, value := range params {
		values.Set(key, fmt.Sprint(value))
	}

	requestPath := "/beacon/" + network + "/" + instance + path
	if len(values) > 0 {
		requestPath += "?" + values.Encode()
	}

	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, "", http.StatusBadRequest, fmt.Errorf("marshaling request body: %w", err)
		}
		reader = bytes.NewReader(payload)
	}

	headers := http.Header{}
	if body != nil {
		headers.Set("Content-Type", "application/json")
	}

	data, status, responseHeaders, err := s.proxyRequest(ctx, method, requestPath, reader, headers)
	if err != nil {
		return nil, "", http.StatusBadGateway, err
	}

	if status < 200 || status >= 300 {
		return nil, "", status, fmt.Errorf("%s", strings.TrimSpace(string(data)))
	}

	contentType := responseHeaders.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json"
	}

	return data, contentType, http.StatusOK, nil
}

func (s *service) ethNodeExecutionRPC(
	ctx context.Context,
	network, instance, method string,
	params []any,
) (any, int, error) {
	body, _, status, err := s.ethNodeExecutionRPCRaw(ctx, network, instance, method, params)
	if err != nil {
		return nil, status, err
	}

	var rpcResp struct {
		Result any `json:"result"`
	}
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("invalid JSON-RPC response: %w", err)
	}

	return rpcResp.Result, http.StatusOK, nil
}

func (s *service) ethNodeExecutionRPCRaw(
	ctx context.Context,
	network, instance, method string,
	params []any,
) ([]byte, string, int, error) {
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
		"id":      1,
	})
	if err != nil {
		return nil, "", http.StatusBadRequest, fmt.Errorf("marshaling JSON-RPC request: %w", err)
	}

	data, status, responseHeaders, err := s.proxyRequest(
		ctx,
		http.MethodPost,
		"/execution/"+network+"/"+instance+"/",
		bytes.NewReader(payload),
		http.Header{"Content-Type": []string{"application/json"}},
	)
	if err != nil {
		return nil, "", http.StatusBadGateway, err
	}

	if status < 200 || status >= 300 {
		return nil, "", status, fmt.Errorf("%s", strings.TrimSpace(string(data)))
	}

	var rpcResp struct {
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &rpcResp); err != nil {
		return nil, "", http.StatusBadGateway, fmt.Errorf("invalid JSON-RPC response: %w", err)
	}

	if rpcResp.Error != nil {
		return nil, "", http.StatusBadGateway, fmt.Errorf("JSON-RPC error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}

	contentType := responseHeaders.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json"
	}

	return data, contentType, http.StatusOK, nil
}

func parseHexUint64(value string) (uint64, error) {
	value = strings.TrimPrefix(value, "0x")
	if value == "" {
		return 0, nil
	}

	parsed, err := strconv.ParseUint(value, 16, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid hex value %q: %w", value, err)
	}

	return parsed, nil
}
