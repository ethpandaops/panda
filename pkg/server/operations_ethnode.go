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
	beacon := func(op *operations.Operation[operations.EthNodeArgs, operations.Media], path string) operations.Binding {
		return operations.Bind(op, func(ctx context.Context, args operations.EthNodeArgs) (operations.Media, error) {
			return s.ethNodeBeacon(ctx, http.MethodGet, args.Network, args.Instance, path, nil, nil)
		})
	}

	execution := func(op *operations.Operation[operations.EthNodeArgs, operations.Media], method string) operations.Binding {
		return operations.Bind(op, func(ctx context.Context, args operations.EthNodeArgs) (operations.Media, error) {
			return s.ethNodeExecution(ctx, args.Network, args.Instance, method, nil)
		})
	}

	return []operations.Binding{
		operations.Bind(operations.EthNodeListNetworks, s.ethNodeListNetworks),
		operations.Bind(operations.EthNodeBeaconGet, func(ctx context.Context, args operations.EthNodeBeaconGetArgs) (operations.Media, error) {
			return s.ethNodeBeacon(ctx, http.MethodGet, args.Network, args.Instance, args.Path, args.Params, nil)
		}),
		operations.Bind(operations.EthNodeBeaconPost, func(ctx context.Context, args operations.EthNodeBeaconPostArgs) (operations.Media, error) {
			return s.ethNodeBeacon(ctx, http.MethodPost, args.Network, args.Instance, args.Path, nil, args.Body)
		}),
		operations.Bind(operations.EthNodeExecutionRPC, func(ctx context.Context, args operations.EthNodeExecutionRPCArgs) (operations.Media, error) {
			if !proxy.ReadOnlyExecutionMethod(args.Method) {
				return operations.Media{}, operations.NewError(http.StatusForbidden,
					fmt.Sprintf("%s is not a read-only JSON-RPC method; ethnode.execution_rpc only reads", args.Method))
			}

			return s.ethNodeExecution(ctx, args.Network, args.Instance, args.Method, args.Params)
		}),
		beacon(operations.EthNodeGetNodeVersion, "/eth/v1/node/version"),
		beacon(operations.EthNodeGetNodeSyncing, "/eth/v1/node/syncing"),
		beacon(operations.EthNodeGetPeers, "/eth/v1/node/peers"),
		beacon(operations.EthNodeGetPeerCount, "/eth/v1/node/peer_count"),
		operations.Bind(operations.EthNodeGetBeaconHeaders, func(ctx context.Context, args operations.EthNodeHeaderArgs) (operations.Media, error) {
			path := "/eth/v1/beacon/headers/" + cmp.Or(args.Slot, "head")

			return s.ethNodeBeacon(ctx, http.MethodGet, args.Network, args.Instance, path, nil, nil)
		}),
		operations.Bind(operations.EthNodeGetFinalityCheckpoints, func(ctx context.Context, args operations.EthNodeFinalityArgs) (operations.Media, error) {
			path := "/eth/v1/beacon/states/" + cmp.Or(args.StateID, "head") + "/finality_checkpoints"

			return s.ethNodeBeacon(ctx, http.MethodGet, args.Network, args.Instance, path, nil, nil)
		}),
		beacon(operations.EthNodeGetConfigSpec, "/eth/v1/config/spec"),
		beacon(operations.EthNodeGetForkSchedule, "/eth/v1/config/fork_schedule"),
		beacon(operations.EthNodeGetDepositContract, "/eth/v1/config/deposit_contract"),
		operations.Bind(operations.EthNodeGetNodeHealth, s.ethNodeHealth),
		execution(operations.EthNodeEthBlockNumber, "eth_blockNumber"),
		execution(operations.EthNodeEthSyncing, "eth_syncing"),
		execution(operations.EthNodeEthChainID, "eth_chainId"),
		execution(operations.EthNodeNetPeerCount, "net_peerCount"),
		execution(operations.EthNodeWeb3ClientVersion, "web3_clientVersion"),
		operations.Bind(operations.EthNodeEthGetBlockByNumber, func(ctx context.Context, args operations.EthNodeBlockArgs) (operations.Media, error) {
			return s.ethNodeExecution(ctx, args.Network, args.Instance, "eth_getBlockByNumber", []any{cmp.Or(args.Block, "latest"), args.FullTx})
		}),
	}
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

func (s *service) ethNodeBeacon(ctx context.Context, method, network, instance, path string, params map[string]any, body any) (operations.Media, error) {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	data, contentType, status, err := s.ethNodeBeaconRequestRaw(ctx, method, network, instance, path, params, body)
	if err != nil {
		return operations.Media{}, operations.NewError(status, err.Error())
	}

	return operations.Media{ContentType: contentType, Body: bytes.NewReader(data)}, nil
}

func (s *service) ethNodeExecution(ctx context.Context, network, instance, method string, params []any) (operations.Media, error) {
	data, contentType, status, err := s.ethNodeExecutionRPCRaw(ctx, network, instance, method, params)
	if err != nil {
		return operations.Media{}, operations.NewError(status, err.Error())
	}

	return operations.Media{ContentType: contentType, Body: bytes.NewReader(data)}, nil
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
