package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

const maxNodeReadBody = 1 << 20

var readOnlyExecutionMethods = map[string]struct{}{
	"eth_blobBaseFee":                         {},
	"eth_blockNumber":                         {},
	"eth_call":                                {},
	"eth_chainId":                             {},
	"eth_createAccessList":                    {},
	"eth_estimateGas":                         {},
	"eth_feeHistory":                          {},
	"eth_gasPrice":                            {},
	"eth_getBalance":                          {},
	"eth_getBlockByHash":                      {},
	"eth_getBlockByNumber":                    {},
	"eth_getBlockReceipts":                    {},
	"eth_getBlockTransactionCountByHash":      {},
	"eth_getBlockTransactionCountByNumber":    {},
	"eth_getCode":                             {},
	"eth_getLogs":                             {},
	"eth_getProof":                            {},
	"eth_getStorageAt":                        {},
	"eth_getTransactionByBlockHashAndIndex":   {},
	"eth_getTransactionByBlockNumberAndIndex": {},
	"eth_getTransactionByHash":                {},
	"eth_getTransactionCount":                 {},
	"eth_getTransactionReceipt":               {},
	"eth_getUncleByBlockHashAndIndex":         {},
	"eth_getUncleByBlockNumberAndIndex":       {},
	"eth_getUncleCountByBlockHash":            {},
	"eth_getUncleCountByBlockNumber":          {},
	"eth_maxPriorityFeePerGas":                {},
	"eth_protocolVersion":                     {},
	"eth_simulateV1":                          {},
	"eth_syncing":                             {},
	"net_listening":                           {},
	"net_peerCount":                           {},
	"net_version":                             {},
	"web3_clientVersion":                      {},
	"web3_sha3":                               {},
	"debug_getRawBlock":                       {},
	"debug_getRawHeader":                      {},
	"debug_getRawReceipts":                    {},
	"debug_getRawTransaction":                 {},
	"debug_traceBlockByHash":                  {},
	"debug_traceBlockByNumber":                {},
	"debug_traceCall":                         {},
	"debug_traceTransaction":                  {},
	"txpool_content":                          {},
	"txpool_inspect":                          {},
	"txpool_status":                           {},
	"admin_nodeInfo":                          {},
	"admin_peers":                             {},
}

type nodeReadKey struct{}

func withNodeRead(ctx context.Context) context.Context {
	return context.WithValue(ctx, nodeReadKey{}, true)
}

func isNodeRead(ctx context.Context) bool {
	nodeRead, _ := ctx.Value(nodeReadKey{}).(bool)

	return nodeRead
}

func classifyNodeRequest(r *http.Request) (*http.Request, bool) {
	if r.Header.Get("Upgrade") != "" {
		return r, false
	}

	switch {
	case strings.HasPrefix(r.URL.Path, "/beacon/"):
		return r, r.Method == http.MethodGet || r.Method == http.MethodHead
	case strings.HasPrefix(r.URL.Path, "/execution/"):
	default:
		return r, false
	}

	if r.Method != http.MethodPost || r.Body == nil || r.Body == http.NoBody {
		return r, false
	}

	if encoding := r.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return r, false
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxNodeReadBody+1))
	if err != nil || len(body) > maxNodeReadBody {
		return withBody(r, io.MultiReader(bytes.NewReader(body), r.Body), r.ContentLength), false
	}

	calls, ok := readOnlyExecutionCalls(body)
	if !ok {
		return withBody(r, bytes.NewReader(body), int64(len(body))), false
	}

	encoded, err := json.Marshal(calls)
	if err != nil {
		return withBody(r, bytes.NewReader(body), int64(len(body))), false
	}

	return withBody(r, bytes.NewReader(encoded), int64(len(encoded))), true
}

func readOnlyExecutionCalls(body []byte) (any, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, false
	}

	if trimmed[0] != '[' {
		var call map[string]json.RawMessage
		if json.Unmarshal(trimmed, &call) != nil || !readOnlyExecutionCall(call) {
			return nil, false
		}

		return call, true
	}

	var batch []map[string]json.RawMessage
	if json.Unmarshal(trimmed, &batch) != nil || len(batch) == 0 {
		return nil, false
	}

	for _, call := range batch {
		if !readOnlyExecutionCall(call) {
			return nil, false
		}
	}

	return batch, true
}

func readOnlyExecutionCall(call map[string]json.RawMessage) bool {
	for key := range call {
		if key != "method" && strings.EqualFold(key, "method") {
			return false
		}
	}

	var method string
	if raw, ok := call["method"]; !ok || json.Unmarshal(raw, &method) != nil {
		return false
	}

	return ReadOnlyExecutionMethod(method)
}

// ReadOnlyExecutionMethod reports whether an execution JSON-RPC method only
// reads node state.
func ReadOnlyExecutionMethod(method string) bool {
	_, ok := readOnlyExecutionMethods[method]

	return ok
}

func withBody(r *http.Request, body io.Reader, length int64) *http.Request {
	out := r.WithContext(r.Context())
	out.Body = struct {
		io.Reader
		io.Closer
	}{body, r.Body}
	out.ContentLength = length

	return out
}
