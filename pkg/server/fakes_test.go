package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	"github.com/mark3labs/mcp-go/client"
	"github.com/sirupsen/logrus"

	blockarchive "github.com/ethpandaops/panda/modules/block_archive"
	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/resource"
	"github.com/ethpandaops/panda/pkg/types"
)

type fakeUpstream struct {
	mu    sync.Mutex
	calls []string
}

func (u *fakeUpstream) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}

	line := fmt.Sprintf("%s %s%s?%s auth=%q delegation=%q datasource=%q body=%s",
		req.Method, req.URL.Host, req.URL.Path, req.URL.RawQuery, req.Header.Get("Authorization"),
		req.Header.Get(proxy.DelegationHeader), req.Header.Get("X-Datasource"), fmt.Sprintf("%q", body))

	u.mu.Lock()
	u.calls = append(u.calls, line)
	u.mu.Unlock()

	header := http.Header{"Content-Type": []string{"application/json"}, "Set-Cookie": []string{"upstream=1"}, "X-Upstream": []string{"1"}}
	payload := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":"0x10","status":"OK","data":{"echo":%q}}`, req.Method+" "+req.URL.Path)
	if strings.HasPrefix(req.URL.Path, "/devnet/token/") {
		payload = `{"token":"eyJ.fake.jwt","user":"alice@example.com","expires_at":"2099-01-01T00:00:00Z"}`
	}

	return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(payload)), Request: req}, nil
}

func (u *fakeUpstream) take() []string {
	u.mu.Lock()
	defer u.mu.Unlock()

	calls := u.calls
	u.calls = nil

	return calls
}

var fakeRoutes = []proxy.ClientRoute{{
	Name: "hosted",
	Client: &routingProxyClient{
		url:          "https://hosted.proxy",
		token:        "server-token",
		clickhouse:   []types.DatasourceInfo{{Type: "clickhouse", Name: "xatu"}},
		prometheus:   []types.DatasourceInfo{{Type: "prometheus", Name: "metrics"}},
		benchmarkoor: []types.DatasourceInfo{{Type: "benchmarkoor", Name: "bench"}},
		devnet: []types.DatasourceInfo{
			{Type: "devnet", Name: "spamoor", Metadata: map[string]string{"domain_suffix": "ethpandaops.io"}},
			{Type: "devnet", Name: "assertoor", Metadata: map[string]string{"domain_suffix": "ethpandaops.io"}},
			{Type: "devnet", Name: "upgradoor", Metadata: map[string]string{"domain_suffix": "ethpandaops.io"}},
			{Type: "devnet", Name: "token", Metadata: map[string]string{"domain_suffix": "ethpandaops.io"}},
		},
		ethnode: true,
	},
}}

func fakeService(t *testing.T, upstream *fakeUpstream, delegated bool) *service {
	t.Helper()

	log := logrus.New()
	log.SetOutput(io.Discard)

	var svc *service
	if delegated {
		svc = hostedTestService(t, upstream, fakeRoutes)
	} else {
		svc = testRoutingService(t, upstream, fakeRoutes)
	}

	archive := blockarchive.New()
	if err := archive.Init(nil); err != nil {
		t.Fatal(err)
	}

	modules := module.NewRegistry(log)
	modules.Add(archive)

	if err := modules.InitModule("block_archive", nil); err != nil {
		t.Fatal(err)
	}

	svc.moduleRegistry = modules
	svc.resourceRegistry = resource.NewRegistry(log)
	svc.uploads = newUploadStore()
	svc.cfg.BaseURL = "https://panda.test"
	svc.cartographoorClient = tracoorOperationCartographoor{networks: map[string]discovery.Network{
		"testnet": {ServiceURLs: &discovery.ServiceURLs{
			Dora:    "https://dora.testnet.example",
			Forky:   "https://forky.testnet.example",
			Tracoor: "https://tracoor.testnet.example",
			Cbt:     "https://cbt.testnet.example",
			CbtApi:  "https://cbt-api.testnet.example",
		}},
		"devnet-a": {Status: "active", ServiceURLs: &discovery.ServiceURLs{
			Spamoor:   "https://spamoor.devnet-a.ethpandaops.io",
			Assertoor: "https://assertoor.devnet-a.ethpandaops.io",
			Upgradoor: "https://upgradoor.devnet-a.ethpandaops.io",
		}},
	}}

	return svc
}

var fixedArgs = map[string]any{
	"datasource":      "xatu",
	"network":         "testnet",
	"instance":        "node-1",
	"workflow":        "deploy",
	"index_or_pubkey": "1",
	"slot_or_hash":    "1",
	"epoch":           "1",
	"uri":             "datasources://list",
	"sql":             "SELECT 1",
	"query":           "up",
	"address":         "not-an-address",
	"frame_id":        "frame-1",
	"block_root":      "0x" + strings.Repeat("ab", 32),
	"path":            "/eth/v1/node/version",
	"method":          "eth_blockNumber",
	"name":            "SLOTS_PER_EPOCH",
	"topic":           "beacon-chain",
	"run_id":          "1",
	"suite_hash":      "abc",
	"job_id":          "missing",
}

var uncataloguedArgs = map[string]map[string]any{
	"benchmarkoor.list_datasources": {},
	"block_archive.download_ssz":    {"network": "testnet", "slot": 1, "block_root": "0x" + strings.Repeat("ab", 32)},
	"block_archive.get_base_url":    {},
	"clickhouse.list_datasources":   {},
	"clickhouse.query_raw":          {"datasource": "xatu", "sql": "SELECT 1"},
	"devnet.list_networks":          {},
	"devnet.token":                  {"network": "devnet-a"},
	"devnet.request":                {"network": "devnet-a", "service": "spamoor", "method": "POST", "path": "/api/spammer/1/start", "body": map[string]any{"x": 1}},
	"dora.get_base_url":             {"network": "testnet"},
	"ethnode.beacon_post":           {"network": "testnet", "instance": "node-1", "path": "/eth/v1/beacon/pool/attestations", "body": []any{}},
	"ethnode.list_datasources":      {},
	"ethnode.web3_client_version":   {"network": "testnet", "instance": "node-1"},
	"evm.faucet":                    {"network": "testnet", "address": "not-an-address"},
	"forky.get_base_url":            {"network": "testnet"},
	"prometheus.list_datasources":   {},
	"tracoor.get_base_url":          {"network": "testnet"},
}

func sampleArgs(id string) map[string]any {
	if args, ok := uncataloguedArgs[id]; ok {
		return args
	}

	op, _ := catalogOperationByID(id)
	args := map[string]any{}

	for _, a := range op.Args {
		if !a.Required {
			continue
		}

		switch value, fixed := fixedArgs[a.Name]; {
		case len(a.Enum) > 0:
			args[a.Name] = a.Enum[0]
		case a.Name == "datasource" && op.def.Needs == operations.NeedsDatasource("prometheus"):
			args[a.Name] = "metrics"
		case a.Name == "datasource" && op.def.Needs == operations.NeedsDatasource("benchmarkoor"):
			args[a.Name] = "bench"
		case a.Name == "network" && op.def.Needs.Kind == operations.RequiresFeature && op.def.Needs.Name != proxy.FeatureFaucet:
			args[a.Name] = "devnet-a"
		case fixed:
			args[a.Name] = value
		case a.Type == "integer":
			args[a.Name] = 1
		case a.Type == "boolean":
			args[a.Name] = true
		case a.Type == "array":
			args[a.Name] = []any{"x"}
		case a.Type == "object":
			args[a.Name] = map[string]any{"k": "v"}
		default:
			args[a.Name] = "x"
		}
	}

	return args
}

func TestOnlyPOSTRunsATriggerOnTheLocalRoute(t *testing.T) {
	upstream := &fakeUpstream{}
	svc := fakeService(t, upstream, false)
	handler := localMCPHandler(svc)

	registry, err := svc.operationRegistry()
	if err != nil {
		t.Fatal(err)
	}

	for _, def := range registry.Definitions() {
		if _, own := operationsWithOwnRoutes[def.ID]; own {
			continue
		}

		body, err := json.Marshal(map[string]any{"args": sampleArgs(def.ID)})
		if err != nil {
			t.Fatal(err)
		}

		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete} {
			req := httptest.NewRequest(method, "http://localhost/api/v1/operations/"+def.ID, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			calls := upstream.take()

			switch {
			case def.Effect != operations.Trigger:
				if rec.Code == http.StatusMethodNotAllowed {
					t.Errorf("%s %s: a read answered 405", method, def.ID)
				}
			case rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost || len(calls) > 0:
				t.Errorf("%s %s: status %d, Allow %q, upstream %v", method, def.ID, rec.Code, rec.Header().Get("Allow"), calls)
			}
		}
	}
}

type usageCapture struct {
	mu   sync.Mutex
	uses []string
}

func (u *usageCapture) record(_ context.Context, operation string, failed, denied bool) {
	u.mu.Lock()
	defer u.mu.Unlock()

	u.uses = append(u.uses, fmt.Sprintf("%s failed=%v denied=%v", operation, failed, denied))
}

func (u *usageCapture) take() []string {
	u.mu.Lock()
	defer u.mu.Unlock()

	uses := u.uses
	u.uses = nil

	return uses
}

func connectionClient(t *testing.T, svc *service, perms hosted.Permissions, usage *usageCapture) *client.Client {
	t.Helper()

	c, _ := connectMCP(t, publicTestHandler(svc, asTestConnection(testConnection(svc, perms, usage.record))))

	return c
}
