package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	blockarchive "github.com/ethpandaops/panda/modules/block_archive"
	"github.com/ethpandaops/panda/pkg/operations"
)

func runAsOperator(svc *service, id, args string) (string, error) {
	media, err := svc.execute(operatorContext(), id, json.RawMessage(args))
	if err != nil {
		return "", err
	}

	body, err := io.ReadAll(media.Body)

	return string(body), err
}

func TestOperationsPassTheUpstreamsAnswerThroughUnchanged(t *testing.T) {
	t.Parallel()

	const (
		root  = "0xabababababababababababababababababababababababababababababababab"
		frame = "0d2855c9-cf83-4b0a-9d83-041f25d39bd5"
		cbt   = "GET cbt.testnet.ethpandaops.io/api/v1"
		bench = "GET hosted.proxy/benchmarkoor/api/v1"
	)

	for _, tc := range []struct{ id, args, request, body string }{
		{"dora.get_network_overview", `{"network":"testnet"}`, "GET dora.testnet.example/api/v1/network/overview?", ""},
		{"dora.get_slot", `{"network":"testnet","slot_or_hash":"` + root + `"}`, "GET dora.testnet.example/api/v1/slot/" + root + "?", ""},
		{"dora.get_epoch", `{"network":"testnet","epoch":"latest"}`, "GET dora.testnet.example/api/v1/epoch/latest?", ""},
		{"dora.get_validator", `{"network":"testnet","index_or_pubkey":"7"}`, "GET dora.testnet.example/api/v1/validator/7?", ""},
		{"dora.get_validators", `{"network":"testnet","status":"active_ongoing"}`, "GET dora.testnet.example/api/v1/validators?limit=100&status=active_ongoing", ""},
		{"forky.get_now", `{"network":"testnet"}`, "GET forky.testnet.example/api/v1/ethereum/now?", ""},
		{"forky.get_frame", `{"network":"testnet","frame_id":"` + frame + `"}`, "GET forky.testnet.example/api/v1/frames/" + frame + "?", ""},
		{"forky.list_nodes", `{"network":"testnet","slot":0,"labels":["a"],"limit":5}`, "POST forky.testnet.example/api/v1/metadata/nodes?", `{"filter":{"slot":0,"labels":["a"]},"pagination":{"limit":5,"offset":0}}`},
		{"tracoor.list_artifacts", `{"network":"testnet","artifact":"beacon_bad_blob","index":0,"order_by":"slot ASC"}`, "POST tracoor.testnet.example/v1/api/list-beacon-bad-blob?", `{"index":0,"pagination":{"limit":100,"offset":0,"order_by":"slot ASC"}}`},
		{"tracoor.count_artifacts", `{"network":"testnet","artifact":"execution_bad_block","block_number":9}`, "POST tracoor.testnet.example/v1/api/count-execution-bad-block?", `{"block_number":9}`},
		{"tracoor.list_unique_values", `{"network":"testnet","artifact":"beacon_state","fields":["node"]}`, "POST tracoor.testnet.example/v1/api/list-unique-beacon-state-values?", `{"fields":["node"]}`},
		{"cbt.list_models", `{"network":"testnet","type":"external","search":"blob"}`, cbt + "/models?search=blob&type=external", ""},
		{"cbt.get_external_model", `{"network":"testnet","id":"a/b.c"}`, cbt + "/models/external/a/b.c?", ""},
		{"cbt.get_external_bounds", `{"network":"testnet"}`, cbt + "/models/external/bounds?", ""},
		{"cbt.get_external_bounds", `{"network":"testnet","id":"db.t"}`, cbt + "/models/external/db.t/bounds?", ""},
		{"cbt.get_transformation_coverage", `{"network":"testnet","database":"db"}`, cbt + "/models/transformations/coverage?database=db", ""},
		{"cbt.get_scheduled_runs", `{"network":"testnet","id":"db.t","database":"ignored"}`, cbt + "/models/transformations/db.t/runs?", ""},
		{"cbt.debug_coverage", `{"network":"testnet","id":"db.t","position":1749600000}`, cbt + "/models/transformations/db.t/coverage/1749600000?", ""},
		{"prometheus.query", `{"datasource":"metrics","query":"up","time":"1700000000.5"}`, "GET hosted.proxy/prometheus/api/v1/query?query=up&time=1700000000", ""},
		{"prometheus.query_range", `{"datasource":"metrics","query":"up","start":"100","end":"200","step":"5m"}`, "GET hosted.proxy/prometheus/api/v1/query_range?end=200&query=up&start=100&step=300", ""},
		{"prometheus.get_label_values", `{"datasource":"metrics","label":"job"}`, "GET hosted.proxy/prometheus/api/v1/label/job/values?", ""},
		{"benchmarkoor.list_runs", `{"client":"geth","limit":25,"filters":{"tests_failed":"gt.0"}}`, bench + "/index/query/runs?client=eq.geth&limit=25&tests_failed=gt.0", ""},
		{"benchmarkoor.get_run", `{"run_id":"r1"}`, bench + "/index/query/runs?limit=1&run_id=eq.r1", ""},
		{"benchmarkoor.get_suite_stats", `{"suite_hash":"abc","max_runs_per_client":5}`, bench + "/index/suites/abc/stats?max_runs_per_client=5", ""},
		{"benchmarkoor.get_file", `{"path":"runs/r 1/result.json"}`, bench + "/files/runs/r 1/result.json?", ""},
		{"ethnode.get_finality_checkpoints", `{"network":"testnet","instance":"node-1"}`, "GET hosted.proxy/beacon/testnet/node-1/eth/v1/beacon/states/head/finality_checkpoints?", ""},
		{"ethnode.beacon_get", `{"network":"testnet","instance":"node-1","path":"eth/v1/x","params":{"id":18446744073709551615}}`, "GET hosted.proxy/beacon/testnet/node-1/eth/v1/x?id=18446744073709551615", ""},
		{"ethnode.eth_get_block_by_number", `{"network":"testnet","instance":"node-1","full_tx":true}`, "POST hosted.proxy/execution/testnet/node-1/?", `{"id":1,"jsonrpc":"2.0","method":"eth_getBlockByNumber","params":["latest",true]}`},
		{"ethnode.execution_rpc", `{"network":"testnet","instance":"node-1","method":"eth_call","params":[{"value":9007199254740993}]}`, "POST hosted.proxy/execution/testnet/node-1/?", `{"id":1,"jsonrpc":"2.0","method":"eth_call","params":[{"value":9007199254740993}]}`},
		{"block_archive.get_block_json", `{"network":"testnet","slot":1,"block_root":"0x` + strings.ToUpper(root[2:]) + `"}`, "GET " + strings.TrimPrefix(blockarchive.DefaultURL, "https://") + "/testnet/1/" + root + ".json?", ""},
		{"workflows.dispatch", `{"workflow":"deploy","inputs":{"mode":"full"}}`, "POST hosted.proxy/workflows/dispatch?", `{"workflow":"deploy","inputs":{"mode":"full"}}`},
		{"spamoor.get_spammer_list", `{"network":"devnet-a"}`, "GET hosted.proxy/devnet/spamoor/devnet-a/api/spammers?", ""},
	} {
		upstream := &fakeUpstream{}
		answer, err := runAsOperator(fakeService(t, upstream, false), tc.id, tc.args)

		require.NoError(t, err, tc.id)
		assert.Equal(t, fakeAnswer, answer, "%s changed the upstream's answer", tc.id)

		calls := upstream.take()
		require.Len(t, calls, 1, tc.id)
		assert.True(t, strings.HasPrefix(calls[0], tc.request+" "), "%s sent %s\nwant %s", tc.id, calls[0], tc.request)
		assert.True(t, strings.HasSuffix(calls[0], "body="+tc.body), "%s sent %s\nwant body %s", tc.id, calls[0], tc.body)
	}
}

func TestOperationsRefuseBadArgumentsBeforeCallingAnything(t *testing.T) {
	t.Parallel()

	upstream := &fakeUpstream{}
	svc := fakeService(t, upstream, false)

	for _, tc := range []struct {
		id, args, reason string
		status           int
	}{
		{"dora.get_slot", `{"network":"testnet"}`, "slot_or_hash is required", 400},
		{"dora.get_slot", `{"network":"testnet","slot_or_hash":"../admin"}`, "must match", 400},
		{"dora.get_slot", `{"network":"nope","slot_or_hash":"1"}`, "Available: [testnet]", 404},
		{"dora.get_slot", `{"network":"testnet","Slot_or_hash":"1"}`, "unknown argument", 400},
		{"dora.get_slot", `{"network":"testnet","slot_or_hash":"../admin","slot_or_hash":null}`, "is required", 400},
		{"dora.get_slot", `[]`, "must be an object", 400},
		{"forky.get_frame", `{"network":"testnet","frame_id":"../x"}`, "must match", 400},
		{"forky.list_frames", `{"network":"testnet","slot":-1}`, "non-negative integer", 400},
		{"tracoor.list_artifacts", `{"network":"testnet","artifact":"nope"}`, "must be one of", 400},
		{"tracoor.list_artifacts", `{"network":"testnet","artifact":"beacon_state","block_number":1}`, "does not filter beacon_state", 400},
		{"tracoor.list_unique_values", `{"network":"testnet","artifact":"beacon_state","fields":["nope"]}`, "unknown field", 400},
		{"benchmarkoor.list_runs", `{"filters":{"limit":"1"}}`, "reserved", 400},
		{"benchmarkoor.list_runs", `{"datasource":"nope"}`, "unknown benchmarkoor datasource", 404},
		{"benchmarkoor.get_file", `{"path":"runs/../../etc/passwd"}`, "without '..'", 400},
		{"ethnode.get_node_version", `{"network":"testnet","instance":"../../x"}`, "must match", 400},
		{"ethnode.eth_get_block_by_number", `{"network":"testnet","instance":"node-1","block":"12"}`, "must match", 400},
		{"block_archive.get_block_json", `{"network":"../x","slot":1,"block_root":"0xab"}`, "must match", 400},
		{"clickhouse.query", `{"datasource":"xatu","sql":"SELECT 1","format":"JSON&readonly=0"}`, "must match", 400},
		{"spamoor.get_spammer_details", `{"network":"devnet-a","id":"../x"}`, "integer", 400},
		{"spamoor.get_spammer_list", `{"network":"devnet-a","nope":1}`, "unknown argument", 400},
	} {
		_, err := runAsOperator(svc, tc.id, tc.args)

		var failed *operations.Error

		require.ErrorAs(t, err, &failed, "%s %s", tc.id, tc.args)
		assert.Equal(t, tc.status, failed.Status, "%s %s: %s", tc.id, tc.args, failed.Message)
		assert.Contains(t, failed.Message, tc.reason, "%s %s", tc.id, tc.args)
	}

	for _, call := range upstream.take() {
		t.Errorf("a refused call reached %s", call)
	}
}

func TestLinkOperationsEscapeWhatTheyAreGiven(t *testing.T) {
	t.Parallel()

	svc := fakeService(t, &fakeUpstream{}, false)

	for _, tc := range []struct{ id, args, url string }{
		{"dora.link_slot", `{"network":"testnet","slot_or_hash":"5"}`, "https://dora.testnet.example/slot/5"},
		{"forky.link_node", `{"network":"testnet","node":"a/b c"}`, "https://forky.testnet.example/node/a/b%20c"},
		{"tracoor.link_artifact", `{"network":"testnet","artifact":"beacon_bad_block"}`, "https://tracoor.testnet.example/beacon_bad_block"},
		{"cbt.link_model", `{"network":"testnet","id":"a/b.c?d"}`, "https://cbt.testnet.ethpandaops.io/models/a%2Fb/c%3Fd"},
		{"benchmarkoor.link_run", `{"run_id":"r/1"}`, "https://bench.example/runs/r%2F1"},
	} {
		answer, err := runAsOperator(svc, tc.id, tc.args)
		require.NoError(t, err, tc.id)

		var link operations.Link

		require.NoError(t, json.Unmarshal([]byte(answer), &link), tc.id)
		assert.Equal(t, tc.url, link.URL, tc.id)
	}
}

func TestUpstreamFailuresKeepTheirStatusAndReason(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		id, args     string
		answer, want string
		status       int
	}{
		{"dora.get_slot", `{"network":"testnet","slot_or_hash":"1"}`, `{"status":"ERROR: slot not found","data":null}`, "slot not found", 200},
		{"benchmarkoor.list_runs", `{}`, `{"error":"bad column"}`, "bad column", 400},
		{"prometheus.query", `{"datasource":"metrics","query":"up{"}`, `{"status":"error","errorType":"bad_data","error":"parse error"}`, "parse error", 422},
		{"ethnode.get_beacon_headers", `{"network":"testnet","instance":"node-1"}`, `{"code":404,"message":"block not found"}`, "block not found", 404},
		{"ethnode.eth_chain_id", `{"network":"testnet","instance":"node-1"}`, `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"no such method"}}`, "no such method", 200},
	} {
		_, err := runAsOperator(fakeService(t, &recordingTransport{status: tc.status, body: tc.answer, contentType: "application/json"}, false), tc.id, tc.args)

		var failed *operations.Error

		require.ErrorAs(t, err, &failed, tc.id)
		assert.Contains(t, failed.Message, tc.want, tc.id)

		want := tc.status
		if want == http.StatusOK {
			want = http.StatusBadGateway
		}

		assert.Equal(t, want, failed.Status, tc.id)
	}
}

func TestTheTrustedListenerRunsTriggersOnlyOnPOSTAndTurnsOldClientsAway(t *testing.T) {
	t.Parallel()

	upstream := &fakeUpstream{}
	svc := fakeService(t, upstream, false)

	var logged bytes.Buffer

	log := logrus.New()
	log.SetOutput(&logged)
	svc.log = log

	handler := localMCPHandler(svc)

	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/api/v2/operations/spamoor.start_spammer", http.StatusMethodNotAllowed},
		{http.MethodPut, "/api/v2/operations/workflows.dispatch", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/v1/operations/dora.get_slot", http.StatusUpgradeRequired},
		{http.MethodGet, "/api/v1/datasources", http.StatusUpgradeRequired},
		{http.MethodPost, "/api/v1/uploads", http.StatusUpgradeRequired},
		{http.MethodPut, "/upload/s3cr3ttoken", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(tc.method, "http://localhost"+tc.path, strings.NewReader(`{"args":{"network":"devnet-a","id":1}}`)))

		assert.Equal(t, tc.status, rec.Code, "%s %s", tc.method, tc.path)

		if tc.status == http.StatusUpgradeRequired {
			assert.Contains(t, rec.Body.String(), "panda upgrade", tc.path)
		}
	}

	assert.Empty(t, upstream.take())
	assert.NotContains(t, logged.String(), "s3cr3ttoken", "an upload link's token was logged")
	assert.Contains(t, logged.String(), "/api/v1/datasources")
}
