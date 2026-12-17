package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
)

var ethnodeSegmentPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$|^[a-z0-9]$`)

func (s *service) ethNodeBindings() []operations.Binding {
	return []operations.Binding{
		bindHandler(operations.EthNodeListDatasources, s.handleEthNodeListDatasources),
		bindHandler(operations.EthNodeListNetworks, s.handleEthNodeListNetworks),
		bindHandler(operations.EthNodeBeaconGet, s.handleEthNodeBeaconGet),
		bindHandler(operations.EthNodeBeaconPost, s.handleEthNodeBeaconPost),
		bindHandler(operations.EthNodeExecutionRPC, s.handleEthNodeExecutionRPC),
		bindHandler(operations.EthNodeGetNodeVersion, func(w http.ResponseWriter, r *http.Request) {
			s.handleEthNodeCuratedBeaconGet(w, r, "/eth/v1/node/version")
		}),
		bindHandler(operations.EthNodeGetNodeSyncing, func(w http.ResponseWriter, r *http.Request) {
			s.handleEthNodeCuratedBeaconGet(w, r, "/eth/v1/node/syncing")
		}),
		bindHandler(operations.EthNodeGetPeers, func(w http.ResponseWriter, r *http.Request) {
			s.handleEthNodeCuratedBeaconGet(w, r, "/eth/v1/node/peers")
		}),
		bindHandler(operations.EthNodeGetPeerCount, func(w http.ResponseWriter, r *http.Request) {
			s.handleEthNodeCuratedBeaconGet(w, r, "/eth/v1/node/peer_count")
		}),
		bindHandler(operations.EthNodeGetBeaconHeaders, s.handleEthNodeBeaconHeaders),
		bindHandler(operations.EthNodeGetFinalityCheckpoints, s.handleEthNodeFinalityCheckpoints),
		bindHandler(operations.EthNodeGetConfigSpec, func(w http.ResponseWriter, r *http.Request) {
			s.handleEthNodeCuratedBeaconGet(w, r, "/eth/v1/config/spec")
		}),
		bindHandler(operations.EthNodeGetForkSchedule, func(w http.ResponseWriter, r *http.Request) {
			s.handleEthNodeCuratedBeaconGet(w, r, "/eth/v1/config/fork_schedule")
		}),
		bindHandler(operations.EthNodeGetDepositContract, func(w http.ResponseWriter, r *http.Request) {
			s.handleEthNodeCuratedBeaconGet(w, r, "/eth/v1/config/deposit_contract")
		}),
		bindHandler(operations.EthNodeGetNodeHealth, s.handleEthNodeHealth),
		bindHandler(operations.EthNodeEthBlockNumber, func(w http.ResponseWriter, r *http.Request) {
			s.handleEthNodeHexRPC(w, r, "eth_blockNumber", "block_number")
		}),
		bindHandler(operations.EthNodeEthSyncing, func(w http.ResponseWriter, r *http.Request) {
			s.handleEthNodeExecutionRPCMethod(w, r, "eth_syncing")
		}),
		bindHandler(operations.EthNodeEthChainID, func(w http.ResponseWriter, r *http.Request) {
			s.handleEthNodeHexRPC(w, r, "eth_chainId", "chain_id")
		}),
		bindHandler(operations.EthNodeEthGetBlockByNumber, s.handleEthNodeGetBlockByNumber),
		bindHandler(operations.EthNodeNetPeerCount, func(w http.ResponseWriter, r *http.Request) {
			s.handleEthNodeHexRPC(w, r, "net_peerCount", "peer_count")
		}),
		bindHandler(operations.EthNodeWeb3ClientVersion, func(w http.ResponseWriter, r *http.Request) {
			s.handleEthNodeExecutionRPCMethod(w, r, "web3_clientVersion")
		}),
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

func (s *service) handleEthNodeListNetworks(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.ethNodeView(w, r); !ok {
		return
	}

	if s.cartographoorClient == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "ethnode network discovery is unavailable")
		return
	}

	active := s.cartographoorClient.GetActiveNetworks()
	items := make([]listItem, 0, len(active))
	for name := range active {
		items = append(items, listItem{
			Name: name,
			Type: "ethnode",
		})
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].Name < items[j].Name
	})

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{"networks": items},
	})
}

func (s *service) ethNodeView(w http.ResponseWriter, r *http.Request) (*callerView, bool) {
	view, err := s.view(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())

		return nil, false
	}

	if len(view.ofType("ethnode")) == 0 {
		writeAPIError(w, http.StatusServiceUnavailable, "Ethnode is not enabled or no node access is available.")

		return nil, false
	}

	return view, true
}

func (s *service) handleEthNodeBeaconGet(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	network, instance, path, err := parseEthNodeBeaconArgs(req.Args)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	body, contentType, status, err := s.ethNodeBeaconRequestRaw(
		r.Context(),
		http.MethodGet,
		network,
		instance,
		path,
		optionalMapArg(req.Args, "params"),
		nil,
	)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writePassthroughResponse(w, http.StatusOK, contentType, body)
}

func (s *service) handleEthNodeBeaconPost(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	network, instance, path, err := parseEthNodeBeaconArgs(req.Args)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	body, contentType, status, err := s.ethNodeBeaconRequestRaw(
		r.Context(),
		http.MethodPost,
		network,
		instance,
		path,
		nil,
		req.Args["body"],
	)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writePassthroughResponse(w, http.StatusOK, contentType, body)
}

func (s *service) handleEthNodeExecutionRPC(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	network, instance, err := parseEthNodeNodeArgs(req.Args)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	method, err := requiredStringArg(req.Args, "method")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	if !proxy.ReadOnlyExecutionMethod(method) {
		writeAPIError(w, http.StatusForbidden, fmt.Sprintf("%s is not a read-only JSON-RPC method; ethnode.execution_rpc only reads", method))
		return
	}

	body, contentType, status, err := s.ethNodeExecutionRPCRaw(r.Context(), network, instance, method, optionalSliceArg(req.Args, "params"))
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writePassthroughResponse(w, http.StatusOK, contentType, body)
}

func (s *service) handleEthNodeCuratedBeaconGet(w http.ResponseWriter, r *http.Request, path string) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	network, instance, err := parseEthNodeNodeArgs(req.Args)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	data, status, err := s.ethNodeBeaconRequest(r.Context(), http.MethodGet, network, instance, path, nil, nil)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: data,
		Meta: map[string]any{
			"network":  network,
			"instance": instance,
			"path":     path,
		},
	})
}

func (s *service) handleEthNodeBeaconHeaders(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	slot := optionalStringArg(req.Args, "slot")
	if slot == "" {
		slot = "head"
	}

	s.handleEthNodeCuratedBeaconPath(w, r, req, fmt.Sprintf("/eth/v1/beacon/headers/%s", url.PathEscape(slot)))
}

func (s *service) handleEthNodeFinalityCheckpoints(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	stateID := optionalStringArg(req.Args, "state_id")
	if stateID == "" {
		stateID = "head"
	}

	s.handleEthNodeCuratedBeaconPath(w, r, req, fmt.Sprintf("/eth/v1/beacon/states/%s/finality_checkpoints", url.PathEscape(stateID)))
}

func (s *service) handleEthNodeCuratedBeaconPath(w http.ResponseWriter, r *http.Request, req operations.Request, path string) {
	network, instance, err := parseEthNodeNodeArgs(req.Args)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	data, status, err := s.ethNodeBeaconRequest(r.Context(), http.MethodGet, network, instance, path, nil, nil)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: data,
		Meta: map[string]any{
			"network":  network,
			"instance": instance,
			"path":     path,
		},
	})
}

func (s *service) handleEthNodeHealth(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	network, instance, err := parseEthNodeNodeArgs(req.Args)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	statusCode, status, err := s.ethNodeBeaconHealthRequest(r.Context(), network, instance)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{"status_code": statusCode},
		Meta: map[string]any{
			"network":  network,
			"instance": instance,
		},
	})
}

func (s *service) handleEthNodeHexRPC(w http.ResponseWriter, r *http.Request, method, field string) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	network, instance, err := parseEthNodeNodeArgs(req.Args)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	result, status, err := s.ethNodeExecutionRPC(r.Context(), network, instance, method, nil)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	hexValue, ok := result.(string)
	if !ok {
		writeAPIError(w, http.StatusBadGateway, "unexpected JSON-RPC result shape")
		return
	}

	parsedValue, err := parseHexUint64(hexValue)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{
			"hex": hexValue,
			field: parsedValue,
		},
		Meta: map[string]any{
			"network":  network,
			"instance": instance,
			"method":   method,
		},
	})
}

func (s *service) handleEthNodeExecutionRPCMethod(w http.ResponseWriter, r *http.Request, method string) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	network, instance, err := parseEthNodeNodeArgs(req.Args)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	result, status, err := s.ethNodeExecutionRPC(r.Context(), network, instance, method, nil)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: result,
		Meta: map[string]any{
			"network":  network,
			"instance": instance,
			"method":   method,
		},
	})
}

func (s *service) handleEthNodeGetBlockByNumber(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	network, instance, err := parseEthNodeNodeArgs(req.Args)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	block := optionalStringArg(req.Args, "block")
	if block == "" {
		block = "latest"
	}

	fullTx, _ := req.Args["full_tx"].(bool)

	result, status, err := s.ethNodeExecutionRPC(r.Context(), network, instance, "eth_getBlockByNumber", []any{block, fullTx})
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: result,
		Meta: map[string]any{
			"network":  network,
			"instance": instance,
			"method":   "eth_getBlockByNumber",
		},
	})
}

func parseEthNodeBeaconArgs(args map[string]any) (string, string, string, error) {
	network, instance, err := parseEthNodeNodeArgs(args)
	if err != nil {
		return "", "", "", err
	}

	path, err := requiredStringArg(args, "path")
	if err != nil {
		return "", "", "", err
	}

	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	return network, instance, path, nil
}

func parseEthNodeNodeArgs(args map[string]any) (string, string, error) {
	network, err := requiredStringArg(args, "network")
	if err != nil {
		return "", "", err
	}

	instance, err := requiredStringArg(args, "instance")
	if err != nil {
		return "", "", err
	}

	if !ethnodeSegmentPattern.MatchString(network) {
		return "", "", fmt.Errorf("invalid network name: must match [a-z0-9-]")
	}

	if !ethnodeSegmentPattern.MatchString(instance) {
		return "", "", fmt.Errorf("invalid instance name: must match [a-z0-9-]")
	}

	return network, instance, nil
}

func (s *service) ethNodeBeaconRequest(
	ctx context.Context,
	method, network, instance, path string,
	params map[string]any,
	body any,
) (any, int, error) {
	responseBody, _, status, err := s.ethNodeBeaconRequestRaw(ctx, method, network, instance, path, params, body)
	if err != nil {
		return nil, status, err
	}

	if len(responseBody) == 0 {
		return map[string]any{}, http.StatusOK, nil
	}

	var data any
	if err := json.Unmarshal(responseBody, &data); err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("invalid beacon JSON response: %w", err)
	}

	return data, http.StatusOK, nil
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

func (s *service) ethNodeBeaconHealthRequest(ctx context.Context, network, instance string) (int, int, error) {
	_, status, _, err := s.proxyRequest(ctx, http.MethodGet, "/beacon/"+network+"/"+instance+"/eth/v1/node/health", nil, nil)
	if err != nil {
		return 0, http.StatusBadGateway, err
	}

	return status, http.StatusOK, nil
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
