package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	"github.com/go-chi/chi/v5"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/sirupsen/logrus"

	blockarchive "github.com/ethpandaops/panda/modules/block_archive"
	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/resource"
	"github.com/ethpandaops/panda/pkg/types"
)

var updateParity = flag.Bool("update-parity", false, "rewrite testdata/operation_parity.json from the running code")

const parityGolden = "testdata/operation_parity.json"

type parityCall struct {
	Status      int      `json:"status,omitempty"`
	ContentType string   `json:"content_type,omitempty"`
	Header      []string `json:"header,omitempty"`
	Error       bool     `json:"error,omitempty"`
	Body        string   `json:"body"`
	Upstream    []string `json:"upstream,omitempty"`
	Usage       []string `json:"usage,omitempty"`
}

type parityRecord struct {
	HTTP       parityCall `json:"http"`
	MCP        parityCall `json:"mcp"`
	AgentAll   parityCall `json:"agent_all"`
	AgentNone  parityCall `json:"agent_none"`
	HostedHTTP parityCall `json:"hosted_http"`
}

type parityGoldenFile struct {
	Operations   []string                `json:"operations"`
	LocalRoutes  []string                `json:"local_routes"`
	HostedRoutes []string                `json:"hosted_routes"`
	Calls        map[string]parityRecord `json:"calls"`
	GrantAllows  map[string][]string     `json:"grant_allows"`
}

type parityUpstream struct {
	mu    sync.Mutex
	calls []string
}

func (u *parityUpstream) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}

	line := fmt.Sprintf("%s %s%s?%s auth=%q delegation=%q datasource=%q body=%s",
		req.Method, req.URL.Host, req.URL.Path, req.URL.RawQuery, req.Header.Get("Authorization"),
		req.Header.Get(proxy.DelegationHeader), req.Header.Get("X-Datasource"), parityDigest(body))

	u.mu.Lock()
	u.calls = append(u.calls, line)
	u.mu.Unlock()

	header := http.Header{"Content-Type": []string{"application/json"}, "Set-Cookie": []string{"upstream=1"}, "X-Upstream": []string{"1"}}
	payload := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":"0x10","status":"OK","data":{"echo":%q}}`, req.Method+" "+req.URL.Path)
	switch {
	case strings.HasPrefix(req.URL.Path, "/devnet/token/"):
		payload = `{"token":"eyJ.parity.jwt","user":"alice@example.com","expires_at":"2099-01-01T00:00:00Z"}`
	case strings.HasPrefix(req.URL.Path, "/api/v1/validator/"):
		payload = `{"status":"OK","data":{"validatorindex":1,"pubkey":"0x` + strings.Repeat("ab", 48) + `","name":"","status":"active_ongoing","isonline":true,"slashed":false,` +
			`"balance":32000000000,"effectivebalance":32000000000,"activationeligibilityepoch":0,"activationepoch":0,` +
			`"exitepoch":18446744073709551615,"withdrawableepoch":18446744073709551615,"withdrawalcredentials":"0x01"}}`
	case req.URL.Path == "/workflows":
		payload = `{"workflows":[{"id":"deploy","repository":"example/app","workflow":"deploy.yml","ref":"main","inputs":[{"name":"mode","enum":["fast","full"],"max_length":0}]}]}`
	case req.URL.Path == "/workflows/dispatch":
		payload = `{"workflow_url":"https://github.com/example/app/actions/workflows/deploy.yml","run_id":1,"run_url":"https://github.com/example/app/actions/runs/1"}`
	case req.URL.Path == "/workflows/run-status":
		payload = `{"run_id":1,"status":"completed","conclusion":"success","html_url":"https://github.com/example/app/actions/runs/1"}`
	case req.URL.Path == "/prometheus/api/v1/query":
		payload = `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"__name__":"up"},"value":[1797540240,"1"]}]}}`
	case strings.HasPrefix(req.URL.Path, "/prometheus/api/v1/label"):
		payload = `{"status":"success","data":["up"]}`
	case parityServiceAnswers[req.URL.Host] != nil:
		payload = parityServiceAnswer(req.URL.Host, req.URL.Path, payload)
	case parityBeaconAnswers[strings.TrimPrefix(req.URL.Path, "/beacon/testnet/node-1")] != "":
		payload = parityBeaconAnswers[strings.TrimPrefix(req.URL.Path, "/beacon/testnet/node-1")]
	case strings.HasPrefix(req.URL.Path, "/execution/"):
		var call struct {
			Method string `json:"method"`
		}

		_ = json.Unmarshal(body, &call)
		if result, ok := parityExecutionResults[call.Method]; ok {
			payload = `{"jsonrpc":"2.0","id":1,"result":` + result + `}`
		}
	case parityRecordedAnswers[req.URL.Host+req.URL.Path] != "":
		recording, _ := os.ReadFile(filepath.Join("testdata", "contracts", parityRecordedAnswers[req.URL.Host+req.URL.Path]))
		payload = string(recording)
	}

	status := http.StatusOK

	if strings.HasPrefix(req.URL.Path, "/devnet/") {
		answer, ok, err := recordedDevnetAnswer(req.Method, req.URL.Path)
		if err != nil {
			return nil, err
		}

		if ok {
			status, payload = answer.status, answer.body
			header.Set("Content-Type", answer.contentType)
		}
	}

	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(payload)), Request: req}, nil
}

var parityBeaconAnswers = map[string]string{
	"/eth/v1/node/version":            `{"data":{"version":"Parity/v1"}}`,
	"/eth/v1/node/syncing":            `{"data":{"head_slot":"1","sync_distance":"0","is_syncing":false,"is_optimistic":false,"el_offline":false}}`,
	"/eth/v1/node/peer_count":         `{"data":{"disconnected":"0","connecting":"0","connected":"1","disconnecting":"0"}}`,
	"/eth/v1/node/peers":              `{"data":[{"peer_id":"p1","enr":null,"last_seen_p2p_address":"/ip4/127.0.0.1/tcp/9000","state":"connected","direction":"inbound"}],"meta":{"count":1}}`,
	"/eth/v1/config/spec":             `{"data":{"SLOTS_PER_EPOCH":"32"}}`,
	"/eth/v1/config/fork_schedule":    `{"data":[{"previous_version":"0x00000000","current_version":"0x00000000","epoch":"0"}]}`,
	"/eth/v1/config/deposit_contract": `{"data":{"chain_id":"1","address":"0x00000000219ab540356cbb839cbe05303d7705fa"}}`,
	"/eth/v1/beacon/headers/head": `{"execution_optimistic":false,"finalized":false,"data":{"root":"0x01","canonical":true,` +
		`"header":{"message":{"slot":"1","proposer_index":"2","parent_root":"0x02","state_root":"0x03","body_root":"0x04"},"signature":"0x05"}}}`,
	"/eth/v1/beacon/states/head/finality_checkpoints": `{"execution_optimistic":false,"finalized":false,"data":{"previous_justified":{"epoch":"1","root":"0x01"},` +
		`"current_justified":{"epoch":"2","root":"0x02"},"finalized":{"epoch":"1","root":"0x01"}}}`,
}

var parityExecutionResults = map[string]string{
	"eth_syncing": `false`,
	"eth_getBlockByNumber": `{"number":"0x10","hash":"0x01","parentHash":"0x02","nonce":"0x0000000000000000","sha3Uncles":"0x03","logsBloom":"0x00",` +
		`"transactionsRoot":"0x04","stateRoot":"0x05","receiptsRoot":"0x06","miner":"0x07","difficulty":"0x0","extraData":"0x","size":"0x1",` +
		`"gasLimit":"0x1c9c380","gasUsed":"0x0","timestamp":"0x1","mixHash":"0x08","transactions":["0x09"],"uncles":[],"withdrawals":[]}`,
}

var parityRecordedAnswers = map[string]string{
	"cbt.testnet.ethpandaops.io/api/v1/models":                              "cbt_mainnet_models.json",
	"cbt.testnet.ethpandaops.io/api/v1/models/external":                     "cbt_mainnet_external_models.json",
	"cbt.testnet.ethpandaops.io/api/v1/models/external/x":                   "cbt_mainnet_external_model.json",
	"cbt.testnet.ethpandaops.io/api/v1/models/external/bounds":              "cbt_mainnet_external_bounds.json",
	"cbt.testnet.ethpandaops.io/api/v1/models/transformations":              "cbt_mainnet_transformations.json",
	"cbt.testnet.ethpandaops.io/api/v1/models/transformations/x":            "cbt_mainnet_transformation.json",
	"cbt.testnet.ethpandaops.io/api/v1/models/transformations/x/coverage/1": "cbt_mainnet_debug_coverage.json",
	"cbt.testnet.ethpandaops.io/api/v1/models/transformations/coverage":     "cbt_mainnet_coverage.json",
	"cbt.testnet.ethpandaops.io/api/v1/models/transformations/runs":         "cbt_mainnet_scheduled_runs.json",
	"cbt.testnet.ethpandaops.io/api/v1/interval/types":                      "cbt_mainnet_interval_types.json",
	"hosted.proxy/benchmarkoor/api/v1/index/":                               "benchmarkoor_index.json",
	"hosted.proxy/benchmarkoor/api/v1/index/query/runs":                     "benchmarkoor_run.json",
	"hosted.proxy/benchmarkoor/api/v1/index/suites/abc/stats":               "benchmarkoor_suite_stats.json",
	"hosted.proxy/benchmarkoor/api/v1/index/live_runs":                      "benchmarkoor_live_runs.json",
	blockarchive.DefaultURL[len("https://"):] + "/api/v1/networks":          "block_archive_networks.json",
}

func (u *parityUpstream) take() []string {
	u.mu.Lock()
	defer u.mu.Unlock()

	calls := u.calls
	u.calls = nil

	return calls
}

func parityDigest(body []byte) string {
	if len(body) <= 160 && !bytes.ContainsAny(body, "\x00") {
		return fmt.Sprintf("%q", body)
	}

	sum := sha256.Sum256(body)

	return fmt.Sprintf("sha256:%x(%d bytes)", sum[:8], len(body))
}

var parityVolatile = []*regexp.Regexp{
	regexp.MustCompile(`/upload/[A-Za-z0-9]+`),
	regexp.MustCompile(`"expires_at":"[^"]*"`),
	regexp.MustCompile(`"(id|job_id)":"[0-9a-f-]{16,}"`),
}

func parityStable(s string) string {
	for _, re := range parityVolatile {
		s = re.ReplaceAllString(s, "<volatile>")
	}

	return s
}

var parityRoutes = []proxy.ClientRoute{{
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

func parityService(t *testing.T, upstream *parityUpstream, delegated bool) *service {
	t.Helper()

	log := logrus.New()
	log.SetOutput(io.Discard)

	var svc *service
	if delegated {
		svc = hostedTestService(t, upstream, parityRoutes)
	} else {
		svc = testRoutingService(t, upstream, parityRoutes)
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
	testTrustedListener(svc).BaseURL = "https://panda.test"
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

var parityFixedArgs = map[string]any{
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
	"frame_id":        "0d2855c9-cf83-4b0a-9d83-041f25d39bd5",
	"block_root":      "0x" + strings.Repeat("ab", 32),
	"path":            "/eth/v1/node/version",
	"method":          "eth_blockNumber",
	"name":            "SLOTS_PER_EPOCH",
	"topic":           "beacon-chain",
	"run_id":          "1",
	"suite_hash":      "abc",
	"job_id":          "missing",
}

var parityUncataloguedArgs = map[string]map[string]any{
	"block_archive.download_ssz":  {"network": "testnet", "slot": 1, "block_root": "0x" + strings.Repeat("ab", 32)},
	"devnet.list_networks":        {},
	"devnet.token":                {"network": "devnet-a"},
	"devnet.request":              {"network": "devnet-a", "service": "spamoor", "method": "POST", "path": "/api/spammer/1/start", "body": map[string]any{"x": 1}},
	"ethnode.beacon_post":         {"network": "testnet", "instance": "node-1", "path": "/eth/v1/beacon/pool/attestations", "body": []any{}},
	"ethnode.web3_client_version": {"network": "testnet", "instance": "node-1"},
}

func paritySampleArgs(id string) map[string]any {
	if args, ok := parityUncataloguedArgs[id]; ok {
		return args
	}

	op, _ := catalogOperationByID(id)
	args := map[string]any{}

	for _, a := range op.Args {
		if !a.Required {
			continue
		}

		switch value, fixed := parityFixedArgs[a.Name]; {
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

func parityOperationIDs(t *testing.T, svc *service) []string {
	t.Helper()

	registry, err := svc.operationRegistry()
	if err != nil {
		t.Fatalf("operation registry: %v", err)
	}

	var ids []string

	for _, def := range registry.Definitions() {
		ids = append(ids, def.ID)

		if _, sampled := parityUncataloguedArgs[def.ID]; sampled == def.Agent {
			t.Errorf("%s: agent=%v, but the sample arguments for operations outside the catalog list it: %v", def.ID, def.Agent, sampled)
		}
	}

	return ids
}

func parityRouteList(t *testing.T, h http.Handler) []string {
	t.Helper()

	router, ok := h.(chi.Routes)
	if !ok {
		t.Fatalf("handler %T does not list its routes", h)
	}

	var routes []string

	if err := chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		routes = append(routes, method+" "+route)

		return nil
	}); err != nil {
		t.Fatal(err)
	}

	slices.Sort(routes)

	return routes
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

func parityAgentClient(t *testing.T, svc *service, perms grant.Permissions, usage *usageCapture) *client.Client {
	t.Helper()

	c, _ := connectMCP(t, publicTestHandler(svc, asTestConnection(testConnection(svc, perms, usage.record))))

	return c
}

func parityToolCall(t *testing.T, c *client.Client, id string, args map[string]any, upstream *parityUpstream, usage *usageCapture) parityCall {
	t.Helper()

	tool := "query"
	if op, ok := catalogOperationByID(id); ok && op.trigger() {
		tool = "trigger"
	}

	res, err := c.CallTool(context.Background(), mcp.CallToolRequest{Params: mcp.CallToolParams{Name: tool, Arguments: map[string]any{"operation": id, "args": args}}})
	call := parityCall{Error: err != nil || res.IsError, Upstream: upstream.take()}
	if !call.Error {
		var text strings.Builder

		for _, content := range res.Content {
			if tc, ok := content.(mcp.TextContent); ok {
				text.WriteString(tc.Text)
			}
		}

		call.Body = parityStable(text.String())
	}

	if usage != nil {
		call.Usage = usage.take()
	}

	return call
}

func parityHTTPCall(t *testing.T, h http.Handler, target string, body []byte, upstream *parityUpstream, usage *usageCapture) parityCall {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "http://localhost"+target, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	call := parityCall{
		Status:      rec.Code,
		ContentType: rec.Header().Get("Content-Type"),
		Header:      parityHeader(rec.Header()),
		Upstream:    upstream.take(),
	}
	if rec.Code < http.StatusBadRequest {
		call.Body = parityStable(rec.Body.String())
	}

	if usage != nil {
		call.Usage = usage.take()
	}

	return call
}

var paritySampleDatasource = map[string]string{"clickhouse": "xatu", "prometheus": "metrics", "benchmarkoor": "bench"}

func parityPartialGrants(t *testing.T, svc *service) map[string]grant.Permissions {
	t.Helper()

	registry, err := svc.operationRegistry()
	if err != nil {
		t.Fatalf("operation registry: %v", err)
	}

	grants := map[string]grant.Permissions{}

	for _, def := range registry.Definitions() {
		switch needs := def.Needs; needs.Kind {
		case operations.RequiresDatasource:
			grants["datasource "+needs.Name] = grant.Permissions{Datasources: []string{needs.Name + "/" + paritySampleDatasource[needs.Name]}}
			grants["other datasource "+needs.Name] = grant.Permissions{Datasources: []string{needs.Name + "/other"}}
		case operations.RequiresNodes:
			grants["nodes"] = grant.Permissions{Features: []string{proxy.FeatureEthNode}}
		case operations.RequiresWorkflow:
			grants["workflow"] = grant.Permissions{Workflows: []string{"deploy"}}
			grants["other workflow"] = grant.Permissions{Workflows: []string{"other"}}
		case operations.RequiresFeature:
			grants["feature "+needs.Name] = grant.Permissions{Features: []string{needs.Name}}
		}
	}

	return grants
}

func parityGrantAllows(t *testing.T, svc *service, perms grant.Permissions, ids []string, upstream *parityUpstream) []string {
	t.Helper()

	usage := &usageCapture{}
	agent := parityAgentClient(t, svc, perms, usage)

	var allowed []string

	for _, id := range ids {
		call := parityToolCall(t, agent, id, paritySampleArgs(id), upstream, usage)

		for _, use := range call.Usage {
			if strings.HasPrefix(use, id+" ") && strings.HasSuffix(use, "denied=false") {
				allowed = append(allowed, id)
			}
		}
	}

	return allowed
}

func parityHeader(header http.Header) []string {
	var lines []string

	for name, values := range header {
		if name != "Content-Type" {
			lines = append(lines, name+": "+strings.Join(values, ", "))
		}
	}

	slices.Sort(lines)

	return lines
}

func TestOperationsKeepTheirRoutesResultsAndUsage(t *testing.T) {
	localUpstream, hostedUpstream := &parityUpstream{}, &parityUpstream{}

	local := parityService(t, localUpstream, false)
	localRouter := trustedRouter(local)
	localHandler := refuseWebPages(testTrustedListener(local))(localRouter)
	localMCP, _ := connectMCP(t, localHandler)

	hostedSvc := parityService(t, hostedUpstream, true)

	allUsage, noneUsage, hostedHTTPUsage := &usageCapture{}, &usageCapture{}, &usageCapture{}
	everything := grant.Permissions{
		AllData:   true,
		Workflows: []string{"deploy"},
		Features:  []string{proxy.FeatureEthNode, proxy.FeatureFaucet, proxy.FeatureUploads, "spamoor", "assertoor", "upgradoor"},
	}
	agentAll := parityAgentClient(t, hostedSvc, everything, allUsage)
	agentNone := parityAgentClient(t, hostedSvc, grant.Permissions{}, noneUsage)
	hostedHTTP := publicTestHandler(hostedSvc, asTestConnection(testConnection(hostedSvc, everything, hostedHTTPUsage.record)))

	got := parityGoldenFile{
		Operations:   parityOperationIDs(t, local),
		LocalRoutes:  parityRouteList(t, localRouter),
		HostedRoutes: parityRouteList(t, hostedMCPHandler(hostedSvc)),
		Calls:        map[string]parityRecord{},
		GrantAllows:  map[string][]string{},
	}

	for name, perms := range parityPartialGrants(t, hostedSvc) {
		got.GrantAllows[name] = parityGrantAllows(t, hostedSvc, perms, got.Operations, hostedUpstream)
	}

	cases := map[string]map[string]any{}
	for _, id := range append(slices.Clone(got.Operations), "unknown.operation") {
		cases[id+" empty"] = map[string]any{}
		cases[id+" sample"] = paritySampleArgs(id)
	}

	for _, name := range slices.Sorted(maps.Keys(cases)) {
		id, _, _ := strings.Cut(name, " ")
		args := cases[name]

		body, err := json.Marshal(map[string]any{"args": args})
		if err != nil {
			t.Fatal(err)
		}

		got.Calls[name] = parityRecord{
			HTTP:       parityHTTPCall(t, localHandler, "/api/v2/operations/"+id, body, localUpstream, nil),
			MCP:        parityToolCall(t, localMCP, id, args, localUpstream, nil),
			AgentAll:   parityToolCall(t, agentAll, id, args, hostedUpstream, allUsage),
			AgentNone:  parityToolCall(t, agentNone, id, args, hostedUpstream, noneUsage),
			HostedHTTP: parityHTTPCall(t, hostedHTTP, "/api/v2/operations/"+id, body, hostedUpstream, hostedHTTPUsage),
		}
	}

	if *updateParity {
		encoded, err := json.MarshalIndent(got, "", " ")
		if err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(parityGolden, append(encoded, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}

		return
	}

	wantBytes, err := os.ReadFile(parityGolden)
	if err != nil {
		t.Fatal(err)
	}

	var want parityGoldenFile
	if err := json.Unmarshal(wantBytes, &want); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(got.Operations, want.Operations) {
		t.Errorf("operation ids changed:\n got  %v\n want %v", got.Operations, want.Operations)
	}

	if !slices.Equal(got.LocalRoutes, want.LocalRoutes) {
		t.Errorf("local routes changed:\n got  %v\n want %v", got.LocalRoutes, want.LocalRoutes)
	}

	if !slices.Equal(got.HostedRoutes, want.HostedRoutes) {
		t.Errorf("hosted agent routes changed:\n got  %v\n want %v", got.HostedRoutes, want.HostedRoutes)
	}

	for _, name := range slices.Sorted(maps.Keys(want.Calls)) {
		gotJSON, _ := json.Marshal(got.Calls[name])
		wantJSON, _ := json.Marshal(want.Calls[name])

		if !bytes.Equal(gotJSON, wantJSON) {
			t.Errorf("%s changed:\n got  %s\n want %s", name, gotJSON, wantJSON)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(want.GrantAllows)) {
		if !slices.Equal(got.GrantAllows[name], want.GrantAllows[name]) {
			t.Errorf("grant %q allows different operations:\n got  %v\n want %v", name, got.GrantAllows[name], want.GrantAllows[name])
		}
	}

	if !slices.Equal(slices.Sorted(maps.Keys(got.GrantAllows)), slices.Sorted(maps.Keys(want.GrantAllows))) {
		t.Errorf("partial grants changed: got %v", slices.Sorted(maps.Keys(got.GrantAllows)))
	}

	if len(got.Calls) != len(want.Calls) {
		t.Errorf("recorded %d calls, golden has %d", len(got.Calls), len(want.Calls))
	}
}

func TestOnlyPOSTRunsATriggerOnTheLocalRoute(t *testing.T) {
	upstream := &parityUpstream{}
	svc := parityService(t, upstream, false)
	handler := localMCPHandler(svc)

	registry, err := svc.operationRegistry()
	if err != nil {
		t.Fatal(err)
	}

	for _, def := range registry.Definitions() {
		body, err := json.Marshal(map[string]any{"args": paritySampleArgs(def.ID)})
		if err != nil {
			t.Fatal(err)
		}

		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete} {
			req := httptest.NewRequest(method, "http://localhost/api/v2/operations/"+def.ID, bytes.NewReader(body))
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

func TestRequestLogOmitsUploadTokens(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	logger := logrus.New()
	logger.SetOutput(&logs)
	svc := service{log: logger}
	handler := svc.logRequest(http.NotFoundHandler())
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/upload/one-time-token", nil))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/v2/operations/uploads.create", nil))

	for path, want := range map[string]bool{"one-time-token": false, "/upload/": true, "/api/v2/operations/uploads.create": true} {
		if strings.Contains(logs.String(), path) != want {
			t.Errorf("want %q in request log: %t, got %s", path, want, logs.String())
		}
	}
}

func TestOlderCLIsAreToldToUpgradePanda(t *testing.T) {
	upstream := &parityUpstream{}
	local := localMCPHandler(parityService(t, upstream, false))

	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodPost, "/api/v1/operations/" + operations.NetworkList.ID},
		{http.MethodGet, "/api/v1/operations/" + operations.NetworkList.ID},
		{http.MethodGet, "/api/v1/datasources"},
		{http.MethodGet, "/api/v1/resources"},
		{http.MethodGet, "/api/v1/resources/read"},
		{http.MethodGet, "/api/v1/workflows"},
		{http.MethodPost, "/api/v1/workflows/dispatch"},
		{http.MethodPost, "/api/v1/workflows/run-status"},
		{http.MethodPost, "/api/v1/uploads"},
	} {
		rec := httptest.NewRecorder()
		local.ServeHTTP(rec, httptest.NewRequest(tc.method, "http://localhost"+tc.path, strings.NewReader(`{"args":{}}`)))

		var answer struct {
			Error string `json:"error"`
		}

		if rec.Code != http.StatusUpgradeRequired || json.Unmarshal(rec.Body.Bytes(), &answer) != nil || !strings.Contains(answer.Error, "run panda upgrade") {
			t.Errorf("%s %s: status %d, body %s; want 426 telling the client to run panda upgrade", tc.method, tc.path, rec.Code, rec.Body.String())
		}

		if calls := upstream.take(); len(calls) > 0 {
			t.Errorf("%s %s reached the upstream: %v", tc.method, tc.path, calls)
		}
	}

	rec := httptest.NewRecorder()
	local.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://localhost/api/v2/operations/"+operations.NetworkList.ID, strings.NewReader(`{"args":{}}`)))

	if rec.Code != http.StatusOK {
		t.Errorf("POST /api/v2/operations/%s: status %d, body %s; want the operation to run", operations.NetworkList.ID, rec.Code, rec.Body.String())
	}
}
