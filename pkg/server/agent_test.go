package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/resource"
	"github.com/ethpandaops/panda/pkg/searchsvc"
	"github.com/ethpandaops/panda/pkg/serverapi"
	"github.com/ethpandaops/panda/pkg/types"
)

func localAgentService(t *testing.T, transport http.RoundTripper) *service {
	t.Helper()

	log := logrus.New()
	log.SetOutput(io.Discard)

	svc := testRoutingService(t, transport, []proxy.ClientRoute{{
		Name:   "local",
		Local:  true,
		Client: &routingProxyClient{url: "https://local.proxy", token: "local-token", clickhouse: []types.DatasourceInfo{{Name: "local-kurtosis"}}},
	}})
	svc.resourceRegistry = resource.NewRegistry(log)

	return svc
}

func testTrustedListener(svc *service) *TrustedListener {
	if svc.listeners.Trusted == nil {
		svc.listeners.Trusted = &TrustedListener{Host: "127.0.0.1", Port: 2480}
	}

	return svc.listeners.Trusted
}

func localMCPHandler(svc *service) http.Handler {
	return trustedRouter(svc, refuseWebPages(testTrustedListener(svc)))
}

func trustedRouter(svc *service, guards ...func(http.Handler) http.Handler) http.Handler {
	svc.mcpServer = svc.newAgentMCPServer()
	svc.buildMCPTransports(testTrustedListener(svc))

	return svc.trustedHandler(guards...)
}

type testIdentity struct {
	agent      func(http.Handler) http.Handler
	person     func(http.Handler) http.Handler
	connection func(ctx context.Context, principal, grantID string) (*grant.Connection, error)
}

func (i testIdentity) AgentMiddleware(next http.Handler) http.Handler  { return i.agent(next) }
func (i testIdentity) PersonMiddleware(next http.Handler) http.Handler { return i.person(next) }
func (testIdentity) Routes(chi.Router)                                 {}

func (i testIdentity) Connection(ctx context.Context, principal, grantID string) (*grant.Connection, error) {
	if i.connection == nil {
		return nil, errors.New("no such connection")
	}

	return i.connection(ctx, principal, grantID)
}

func publicTestHandlerFor(svc *service, identity testIdentity) http.Handler {
	if svc.listeners.Public == nil {
		svc.listeners.Public = &PublicListener{URL: "https://panda.test"}
	}

	svc.listeners.Public.Identity = identity

	if svc.mcpServer == nil {
		svc.mcpServer = svc.newAgentMCPServer()
	}

	svc.connectionMCP = svc.buildConnectionMCP()

	return svc.publicHandler(identity)
}

func publicTestHandler(svc *service, agent func(http.Handler) http.Handler) http.Handler {
	return publicTestHandlerFor(svc, testIdentity{agent: agent, person: passThrough})
}

func hostedMCPHandler(svc *service) http.Handler {
	return publicTestHandler(svc, passThrough)
}

func testProxyHeaders(_ context.Context, audience string) (http.Header, error) {
	return http.Header{
		"Authorization":        []string{"Bearer " + personToken},
		proxy.DelegationHeader: []string{"assertion-for-" + audience},
	}, nil
}

func testConnection(svc *service, perms grant.Permissions, record func(context.Context, string, bool, bool)) *authority {
	return svc.connectionAuthority(&grant.Connection{Principal: "alice", GrantID: "grt_test", Permissions: perms, ProxyHeaders: testProxyHeaders, Record: record})
}

func asTestConnection(auth *authority) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(withAuthority(r.Context(), auth)))
		})
	}
}

var testLimits = config.ServerLimits{MCPResultBytes: 60_000, ResponseBytes: 4 << 20}

func operatorAuthority() *authority {
	return &authority{kind: principalOperator, proxy: proxyAccess{ownCredentials: true, signedIn: func() bool { return true }}, limits: testLimits}
}

func operatorContext() context.Context {
	return withAuthority(context.Background(), operatorAuthority())
}

func asOperatorRequest(r *http.Request) *http.Request {
	return r.WithContext(withAuthority(r.Context(), operatorAuthority()))
}

func serveAsOperator(svc *service, operationID string, w http.ResponseWriter, r *http.Request) bool {
	return svc.serveOperation(operationID, w, r.WithContext(withAuthority(r.Context(), svc.operatorAuthority())))
}

func connectMCP(t *testing.T, handler http.Handler) (*client.Client, *mcp.InitializeResult) {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return connectMCPVersion(t, srv.URL+"/mcp", mcp.LATEST_PROTOCOL_VERSION)
}

func connectMCPVersion(t *testing.T, endpoint, version string) (*client.Client, *mcp.InitializeResult) {
	t.Helper()

	c, err := client.NewStreamableHttpClient(endpoint)
	if err != nil {
		t.Fatalf("creating MCP client: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("starting MCP client: %v", err)
	}

	init, err := c.Initialize(context.Background(), mcp.InitializeRequest{Params: mcp.InitializeParams{
		ProtocolVersion: version,
		ClientInfo:      mcp.Implementation{Name: "test", Version: "1"},
	}})
	if err != nil {
		t.Fatalf("initializing MCP session: %v", err)
	}

	return c, init
}

func listTools(t *testing.T, c *client.Client) map[string]mcp.Tool {
	t.Helper()

	res, err := c.ListTools(context.Background(), mcp.ListToolsRequest{})
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}

	tools := make(map[string]mcp.Tool, len(res.Tools))
	for _, tool := range res.Tools {
		tools[tool.Name] = tool
	}

	return tools
}

func callTool(t *testing.T, c *client.Client, name string, args map[string]any) (string, bool) {
	t.Helper()

	res, err := c.CallTool(context.Background(), mcp.CallToolRequest{Params: mcp.CallToolParams{Name: name, Arguments: args}})
	if err != nil {
		t.Fatalf("tools/call %s: %v", name, err)
	}

	var text strings.Builder

	for _, content := range res.Content {
		if tc, ok := content.(mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}

	return text.String(), res.IsError
}

func TestAgentMCPIsTheSameLocallyAndHosted(t *testing.T) {
	t.Parallel()

	localClient, localInit := connectMCP(t, localMCPHandler(localAgentService(t, &recordingTransport{})))
	hostedTransport := &recordingTransport{}
	hostedClient, hostedInit := connectMCP(t, hostedMCPHandler(hostedTestService(t, hostedTransport, nil)))

	local := listTools(t, localClient)
	if names := slices.Sorted(maps.Keys(local)); !slices.Equal(names, []string{"query", "search", "trigger"}) {
		t.Fatalf("local tools = %v, want query, search, trigger", names)
	}

	hosted := listTools(t, hostedClient)
	if _, ok := hosted["trigger"]; ok || len(hosted) != 2 {
		t.Fatalf("hosted tools without a connection = %v, want search and query", hosted)
	}

	for name, tool := range hosted {
		localJSON, _ := json.Marshal(local[name])
		hostedJSON, _ := json.Marshal(tool)

		if string(localJSON) != string(hostedJSON) {
			t.Fatalf("%s differs:\nlocal  %s\nhosted %s", name, localJSON, hostedJSON)
		}
	}

	if localInit.Instructions == "" || localInit.Instructions != hostedInit.Instructions {
		t.Fatalf("instructions differ: local %q, hosted %q", localInit.Instructions, hostedInit.Instructions)
	}

	for _, tool := range []string{"search", "query"} {
		text, isErr := callTool(t, hostedClient, tool, map[string]any{"query": "network", "operation": "network.list"})
		if !isErr || !strings.Contains(text, "not authenticated") {
			t.Fatalf("hosted %s without a caller = %q (error %v), want not authenticated", tool, text, isErr)
		}
	}

	if hostedTransport.last != nil {
		t.Fatalf("hosted call without a caller reached the proxy at %s", hostedTransport.last.URL)
	}
}

func TestLocalQueryRunsThroughTheLocalProxyWithTheServersCredentials(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: "x\n1\n", contentType: "text/tab-separated-values"}
	c, _ := connectMCP(t, localMCPHandler(localAgentService(t, transport)))

	text, isErr := callTool(t, c, "query", map[string]any{
		"operation": "clickhouse.query",
		"args":      map[string]any{"datasource": "local-kurtosis", "sql": "SELECT 1 AS x"},
	})
	if isErr || text != "x\n1\n" {
		t.Fatalf("query = %q (error %v), want the proxy's rows", text, isErr)
	}

	if got := transport.last.URL.Host; got != "local.proxy" {
		t.Fatalf("proxied host = %q, want local.proxy", got)
	}

	if got := transport.last.Header.Get("Authorization"); got != "Bearer local-token" {
		t.Fatalf("Authorization = %q, want the server's own token", got)
	}

	if got := transport.last.Header.Get(proxy.DelegationHeader); got != "" {
		t.Fatalf("%s = %q, want none locally", proxy.DelegationHeader, got)
	}
}

type stubExamples []resource.SearchResult

func (s stubExamples) Search(string, int) ([]resource.SearchResult, error) { return s, nil }

type stubRunbooks []resource.RunbookSearchResult

func (s stubRunbooks) Search(string, int) ([]resource.RunbookSearchResult, error) { return s, nil }

func (s stubRunbooks) Tags() []string { return []string{"finality"} }

func TestSearchReturnsOperationsAndKnowledge(t *testing.T) {
	t.Parallel()

	log := logrus.New()
	log.SetOutput(io.Discard)

	runbooks := stubRunbooks{{Runbook: types.Runbook{Name: "Investigate finality delay", Tags: []string{"finality"}}, Score: 0.9}}

	svc := localAgentService(t, &recordingTransport{})
	svc.searchService = searchsvc.New(
		stubExamples{{CategoryKey: "blocks", Example: types.Example{Name: "Blocks per client", Query: "SELECT 1", Target: "xatu"}, Score: 0.9}},
		module.NewRegistry(log),
		runbooks, runbooks,
		nil, nil, nil, nil,
	)

	c, _ := connectMCP(t, localMCPHandler(svc))

	text, isErr := callTool(t, c, "search", map[string]any{"query": "clickhouse query blocks"})
	if isErr {
		t.Fatalf("search failed: %s", text)
	}

	var result agentSearchResult
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatalf("decoding %q: %v", text, err)
	}

	if len(result.Operations) == 0 || result.Operations[0].ID != "clickhouse.query" || result.Operations[0].Tool != "query" || len(result.Operations[0].Args) != 0 {
		t.Fatalf("operations = %+v, want clickhouse.query first, as id and summary only", result.Operations)
	}

	if result.Examples == nil || len(result.Examples.Results) != 1 || result.Runbooks == nil || len(result.Runbooks.Results) != 1 {
		t.Fatalf("knowledge = examples %+v, runbooks %+v, want one of each", result.Examples, result.Runbooks)
	}

	text, isErr = callTool(t, c, "search", map[string]any{"query": "clickhouse.query, prometheus.query"})
	if isErr {
		t.Fatalf("search by id failed: %s", text)
	}

	result = agentSearchResult{}
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatalf("decoding %q: %v", text, err)
	}

	if ids := operationIDs(result.Operations); !slices.Equal(ids, []string{"clickhouse.query", "prometheus.query"}) ||
		len(result.Operations[0].Args) == 0 || len(result.Operations[1].Args) == 0 || result.Examples != nil || result.Runbooks != nil {
		t.Fatalf("search by id = %+v, want just those two operations with their args", result)
	}

	text, isErr = callTool(t, c, "search", map[string]any{"query": "finality", "type": "runbooks", "tag": "finality"})
	if isErr {
		t.Fatalf("filtered search failed: %s", text)
	}

	result = agentSearchResult{}
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatalf("decoding %q: %v", text, err)
	}

	if result.Examples != nil || result.Runbooks == nil || result.Runbooks.TagFilter != "finality" {
		t.Fatalf("type=runbooks tag=finality: examples %+v, runbooks %+v, want only tagged runbooks", result.Examples, result.Runbooks)
	}

	if text, isErr := callTool(t, c, "search", map[string]any{"query": "x", "tag": "finality"}); !isErr {
		t.Fatalf("tag without type=runbooks = %q, want an error", text)
	}
}

func connectionMCPHandler(svc *service, perms grant.Permissions) http.Handler {
	return publicTestHandler(svc, asTestConnection(testConnection(svc, perms, nil)))
}

func searchOps(t *testing.T, c *client.Client, query string) map[string]serverapi.SearchOperation {
	t.Helper()

	text, isErr := callTool(t, c, "search", map[string]any{"query": query})
	if isErr {
		t.Fatalf("search %q failed: %s", query, text)
	}

	var result agentSearchResult
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatalf("decoding %q: %v", text, err)
	}

	ops := make(map[string]serverapi.SearchOperation, len(result.Operations))
	for _, op := range result.Operations {
		ops[op.ID] = op
	}

	return ops
}

func argEnum(op serverapi.SearchOperation, name string) []string {
	for _, a := range op.Args {
		if a.Name == name {
			return a.Enum
		}
	}

	return nil
}

func TestHostedConnectionOnlyQueriesGrantedDatasources(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: "x\n1\n", contentType: "text/tab-separated-values"}
	svc := hostedTestService(t, transport, []proxy.ClientRoute{{
		Name:   "hosted",
		Client: &routingProxyClient{url: "https://hosted.proxy", clickhouse: []types.DatasourceInfo{{Name: "xatu"}, {Name: "secret"}}},
	}})

	c, _ := connectMCP(t, connectionMCPHandler(svc, grant.Permissions{Datasources: []string{"clickhouse/xatu"}}))

	if _, ok := listTools(t, c)["trigger"]; ok {
		t.Fatal("trigger is listed for a connection without actions")
	}

	ops := searchOps(t, c, "")
	if _, ok := ops["clickhouse.query"]; !ok {
		t.Fatalf("empty search = %v, want clickhouse.query listed", slices.Collect(maps.Keys(ops)))
	}

	if enum := argEnum(searchOps(t, c, "clickhouse.query")["clickhouse.query"], "datasource"); !slices.Equal(enum, []string{"xatu"}) {
		t.Fatalf("clickhouse.query datasources = %v, want [xatu]", enum)
	}

	for id := range ops {
		if strings.HasPrefix(id, "prometheus.") || strings.HasPrefix(id, "ethnode.") || strings.HasPrefix(id, "workflows.") {
			t.Fatalf("search offered %s to a connection without it", id)
		}
	}

	if ops := searchOps(t, c, "prometheus.query workflows.dispatch"); len(ops) != 0 {
		t.Fatalf("search by id described %v to a connection without them", slices.Collect(maps.Keys(ops)))
	}

	text, isErr := callTool(t, c, "query", map[string]any{
		"operation": "clickhouse.query",
		"args":      map[string]any{"datasource": "secret", "sql": "SELECT 1"},
	})
	if !isErr || !strings.Contains(text, `may not query clickhouse datasource "secret"`) || !strings.Contains(text, "xatu") {
		t.Fatalf("query on secret = %q (error %v), want a refusal naming xatu", text, isErr)
	}

	if transport.last != nil {
		t.Fatalf("a refused query reached the proxy at %s", transport.last.URL)
	}

	text, isErr = callTool(t, c, "query", map[string]any{
		"operation": "clickhouse.query",
		"args":      map[string]any{"datasource": "xatu", "sql": "SELECT 1"},
	})
	if isErr || text != "x\n1\n" {
		t.Fatalf("query on xatu = %q (error %v), want the proxy's rows", text, isErr)
	}
}

func TestHostedConnectionOnlyDispatchesGrantedWorkflows(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{"workflow_url":"https://example.com/run"}`, contentType: "application/json"}
	svc := hostedTestService(t, transport, []proxy.ClientRoute{{
		Name:   "hosted",
		Client: &routingProxyClient{url: "https://hosted.proxy"},
	}})

	c, _ := connectMCP(t, connectionMCPHandler(svc, grant.Permissions{Workflows: []string{"deploy"}}))

	if _, ok := listTools(t, c)["trigger"]; !ok {
		t.Fatal("trigger is not listed for a connection with a workflow")
	}

	ops := searchOps(t, c, "workflow clickhouse faucet upload")

	dispatch, ok := searchOps(t, c, "workflows.dispatch")["workflows.dispatch"]
	if !ok || dispatch.Tool != "trigger" || !slices.Equal(argEnum(dispatch, "workflow"), []string{"deploy"}) {
		t.Fatalf("workflows.dispatch = %+v (found %v), want the trigger tool limited to deploy", dispatch, ok)
	}

	for _, id := range []string{"clickhouse.query", "evm.faucet_start", "uploads.create"} {
		if _, ok := ops[id]; ok {
			t.Fatalf("search offered %s to a connection with only a workflow", id)
		}
	}

	text, isErr := callTool(t, c, "trigger", map[string]any{"operation": "workflows.dispatch", "args": map[string]any{"workflow": "release"}})
	if !isErr || !strings.Contains(text, `may not use workflow "release"`) || transport.last != nil {
		t.Fatalf("dispatching release = %q (error %v), want a refusal before the proxy", text, isErr)
	}

	text, isErr = callTool(t, c, "trigger", map[string]any{"operation": "workflows.dispatch", "args": map[string]any{"workflow": "deploy"}})
	if isErr || transport.last == nil || transport.last.URL.Path != "/workflows/dispatch" {
		t.Fatalf("dispatching deploy = %q (error %v), want it sent to the proxy", text, isErr)
	}
}

func TestLocalSearchOffersEveryOperationButClusterCommands(t *testing.T) {
	t.Parallel()

	c, _ := connectMCP(t, localMCPHandler(localAgentService(t, &recordingTransport{})))
	all := searchOps(t, c, "")

	for _, def := range operationCatalog {
		if _, offered := all[def.ID]; offered == (def.Needs == operations.NeedsClusters) {
			t.Errorf("empty search offered %s: %v", def.ID, offered)
		}
	}

	for id, tool := range map[string]string{"evm.faucet_start": "trigger", "uploads.create": "trigger", "workflows.dispatch": "trigger", "ethnode.list_networks": "query"} {
		op, ok := searchOps(t, c, id)[id]
		if !ok || op.Tool != tool {
			t.Fatalf("local search %s = %+v (found %v), want it on %s", id, op, ok, tool)
		}
	}
}

func TestAgentMCPServesThePandaSkill(t *testing.T) {
	t.Parallel()

	for name, handler := range map[string]http.Handler{
		"local":  localMCPHandler(localAgentService(t, &recordingTransport{})),
		"hosted": hostedMCPHandler(hostedTestService(t, &recordingTransport{}, nil)),
	} {
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)

		rpc := func(method string, params map[string]any) map[string]any {
			body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": method, "params": params})

			resp, err := http.Post(srv.URL+"/mcp", "application/json", strings.NewReader(string(body)))
			if err != nil {
				t.Fatalf("%s %s: %v", name, method, err)
			}
			defer func() { _ = resp.Body.Close() }()

			var out map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				t.Fatalf("%s %s: decoding: %v", name, method, err)
			}

			return out
		}

		listed := rpc("skills/list", nil)
		skills, _ := listed["result"].(map[string]any)["skills"].([]any)
		if len(skills) != 1 {
			t.Fatalf("%s skills/list = %v, want one skill", name, listed)
		}

		entry, _ := skills[0].(map[string]any)
		if entry["uri"] != "skill://panda/SKILL.md" || entry["frontmatter"].(map[string]any)["name"] != "panda" {
			t.Fatalf("%s skill entry = %v", name, entry)
		}

		got := rpc("skills/get", map[string]any{"uri": "skill://panda/SKILL.md"})
		if fetched, _ := got["result"].(map[string]any)["skill"].(map[string]any); fetched["uri"] != entry["uri"] {
			t.Fatalf("%s skills/get = %v", name, got)
		}

		if code := rpc("skills/get", map[string]any{"uri": "skill://other/SKILL.md"})["error"].(map[string]any)["code"]; code != float64(mcp.INVALID_PARAMS) {
			t.Fatalf("%s skills/get of an unknown skill: code %v, want %d", name, code, mcp.INVALID_PARAMS)
		}

		c, init := connectMCP(t, handler)
		if _, ok := init.Capabilities.Extensions[skillsExtension]; !ok || init.Capabilities.Resources == nil {
			t.Fatalf("%s capabilities = %+v, want resources and the skills extension", name, init.Capabilities)
		}

		if res := init.Capabilities.Resources; res.Subscribe || res.ListChanged || init.Capabilities.Logging != nil {
			t.Errorf("%s advertises resource subscriptions, list changes or logging, which it never sends: %+v", name, init.Capabilities)
		}

		legacy, negotiated := connectMCPVersion(t, srv.URL+"/mcp", mcp.ProtocolVersion20250618)
		require.Equal(t, mcp.ProtocolVersion20250618, negotiated.ProtocolVersion)

		for method, params := range map[string]map[string]string{
			"logging/setLevel":    {"level": "info"},
			"resources/subscribe": {"uri": "skill://panda/SKILL.md"},
		} {
			answer, err := legacy.GetTransport().SendRequest(t.Context(), transport.JSONRPCRequest{
				JSONRPC: mcp.JSONRPC_VERSION, ID: mcp.NewRequestId(7), Method: method, Params: params,
			})
			require.NoError(t, err, method)
			require.NotNil(t, answer.Error, method)
			require.Equal(t, mcp.METHOD_NOT_FOUND, answer.Error.Code, method)
		}

		read, err := c.ReadResource(context.Background(), mcp.ReadResourceRequest{Params: mcp.ReadResourceParams{URI: "skill://panda/SKILL.md"}})
		if err != nil || len(read.Contents) != 1 {
			t.Fatalf("%s resources/read: %v %v", name, read, err)
		}

		text := read.Contents[0].(mcp.TextResourceContents).Text
		sum := sha256.Sum256([]byte(text))
		file, _ := entry["resources"].([]any)[0].(map[string]any)

		if file["digest"] != "sha256:"+hex.EncodeToString(sum[:]) || file["size"] != float64(len(text)) {
			t.Fatalf("%s SKILL.md does not match its manifest entry %v", name, file)
		}
	}
}

type fixedSimilarity map[string]map[string]float64

func (f fixedSimilarity) Similarity(query string) (map[string]float64, error) { return f[query], nil }

func TestSearchRanksOperationsByMeaningWhenEmbeddingsAreAvailable(t *testing.T) {
	t.Parallel()

	svc := localAgentService(t, &recordingTransport{})
	caller := operatorAuthority()

	if ops := svc.searchOperations(caller, "skipped duties"); len(ops) != 0 {
		t.Fatalf("keyword search for words no operation contains = %v, want none", ops)
	}

	svc.operationIndex = fixedSimilarity{
		"skipped duties": {"dora.get_slot": 0.62, "clickhouse.query": 0.55, "network.list": 0.1},
		"network list":   {"clickhouse.query": 0.52, "network.list": 0.5},
	}

	ops := svc.searchOperations(caller, "skipped duties")
	if len(ops) != operationSearchLimit || ops[0].ID != "dora.get_slot" || ops[1].ID != "clickhouse.query" {
		t.Fatalf("semantic ranking = %v, want dora.get_slot then clickhouse.query, capped at %d", operationIDs(ops), operationSearchLimit)
	}

	ops = svc.searchOperations(caller, "network list")
	if ops[0].ID != "network.list" {
		t.Fatalf("ranking with a keyword match = %v, want network.list first: its words lift it over a slightly closer meaning", operationIDs(ops))
	}
}

func operationIDs(ops []serverapi.SearchOperation) []string {
	ids := make([]string, 0, len(ops))
	for _, op := range ops {
		ids = append(ids, op.ID)
	}

	return ids
}

func TestUploadLinkCarriesOneFileFromDisk(t *testing.T) {
	t.Parallel()

	svc := localAgentService(t, &recordingTransport{})
	svc.uploads = newUploadStore()
	testTrustedListener(svc).BaseURL = "https://panda.test"
	handler := localMCPHandler(svc)
	c, _ := connectMCP(t, handler)

	text, isErr := callTool(t, c, "trigger", map[string]any{"operation": "uploads.create", "args": map[string]any{"name": "logs.tar.gz"}})
	if isErr {
		t.Fatalf("uploads.create without content failed: %s", text)
	}

	var link operations.Upload
	if err := json.Unmarshal([]byte(text), &link); err != nil || link.Method != http.MethodPut || !strings.HasPrefix(link.UploadURL, "https://panda.test/upload/") {
		t.Fatalf("uploads.create = %s, want a PUT upload_url on the server", text)
	}

	put := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, link.UploadURL, strings.NewReader(body)))

		return rec
	}

	for range uploadLinkMaxReceiving {
		svc.uploads.receiving <- struct{}{}
	}

	if busy := put("\x1f\x8b binary log bytes"); busy.Code != http.StatusServiceUnavailable {
		t.Fatalf("PUT while panda receives other uploads = %d, want 503", busy.Code)
	}

	for range uploadLinkMaxReceiving {
		<-svc.uploads.receiving
	}

	first := put("\x1f\x8b binary log bytes")

	var stored operations.Upload
	if first.Code != http.StatusOK || json.Unmarshal(first.Body.Bytes(), &stored) != nil || !strings.HasPrefix(stored.PreviewURL, "https://panda.test/u/") {
		t.Fatalf("first PUT = %d %s, want the stored preview", first.Code, first.Body.String())
	}

	if it, ok := svc.uploads.get(stored.ID); !ok || it.name != "logs.tar.gz" || string(it.data) != "\x1f\x8b binary log bytes" {
		t.Fatalf("stored upload = %+v (found %v), want the PUT body under the requested name", it, ok)
	}

	if again := put("second file"); again.Code != http.StatusNotFound {
		t.Fatalf("second PUT on the same link = %d, want 404", again.Code)
	}

	for i := range uploadLinkMaxPerConnection + 1 {
		text, isErr := callTool(t, c, "trigger", map[string]any{"operation": "uploads.create", "args": map[string]any{"name": "more.log"}})
		if isErr != (i == uploadLinkMaxPerConnection) {
			t.Fatalf("waiting link %d: isError=%v (%s), want links refused only past %d", i+1, isErr, text, uploadLinkMaxPerConnection)
		}
	}
}

func TestAConnectionsCallWithArgumentsThatAreNotAnObjectIsRecordedAsFailed(t *testing.T) {
	t.Parallel()

	usage := &usageCapture{}
	c := connectionClient(t, fakeService(t, &fakeUpstream{}, true), grant.Permissions{AllData: true}, usage)

	text, isErr := callTool(t, c, "query", map[string]any{"operation": "network.list", "args": "not an object"})
	if !isErr {
		t.Fatalf("query with string args succeeded: %s", text)
	}

	if got, want := usage.take(), []string{"network.list failed=true denied=false"}; !slices.Equal(got, want) {
		t.Fatalf("usage = %v, want %v", got, want)
	}
}

func TestAgentsLearnWhatAnOperationReturns(t *testing.T) {
	t.Parallel()

	c, _ := connectMCP(t, localMCPHandler(fakeService(t, &fakeUpstream{}, false)))

	link := searchOps(t, c, "dora.link_slot")["dora.link_slot"]
	require.Equal(t, "{url: string}", link.Returns, "an answer panda creates is outlined from its type")

	host := searchOps(t, c, "upgradoor.get_config")["upgradoor.get_config"]
	require.Contains(t, host.Returns, "API spec: {", "a devnet service's answer is outlined from its spec")

	slot := searchOps(t, c, "dora.get_slot")["dora.get_slot"]
	require.Equal(t, operations.UpstreamAnswer, slot.Returns)
}

func TestACallThatLeavesItsArgumentsOutsideArgsIsToldWhereTheyGo(t *testing.T) {
	t.Parallel()

	upstream, usage := &fakeUpstream{}, &usageCapture{}
	connected := fakeService(t, upstream, true)
	public := publicTestHandler(connected, asTestConnection(testConnection(connected, grant.Permissions{AllData: true}, usage.record)))
	trusted := localMCPHandler(fakeService(t, upstream, false))

	for name, handler := range map[string]http.Handler{"trusted": trusted, "public": public} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://localhost/api/v2/operations/dora.get_slot", strings.NewReader(`{"network":"testnet","slot_or_hash":"1"}`)))
		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
		assert.Contains(t, rec.Body.String(), "network belongs inside args", name)

		c, _ := connectMCP(t, handler)

		text, isErr := callTool(t, c, "query", map[string]any{"operation": "dora.get_slot", "network": "testnet", "slot_or_hash": "1"})
		assert.True(t, isErr, name)
		assert.Contains(t, text, "network belongs inside args", name)

		text, isErr = callTool(t, c, "query", map[string]any{"operation": "dora.get_slot", "args": map[string]any{"network": "testnet", "slot_or_hash": "1"}})
		assert.False(t, isErr, "%s: %s", name, text)
	}

	assert.Len(t, upstream.take(), 2, "only the calls with args reach Dora")
	assert.Equal(t, []string{"dora.get_slot failed=true denied=false", "dora.get_slot failed=true denied=false", "dora.get_slot failed=false denied=false"}, usage.take())
}

func TestResourcesReadServesTheSkillOnEveryListener(t *testing.T) {
	t.Parallel()

	connected := fakeService(t, &fakeUpstream{}, true)
	public := publicTestHandler(connected, asTestConnection(testConnection(connected, grant.Permissions{}, func(context.Context, string, bool, bool) {})))
	trusted := localMCPHandler(fakeService(t, &fakeUpstream{}, false))

	skill, ok := agentSkillFile("skill://panda/SKILL.md")
	require.True(t, ok)

	for name, handler := range map[string]http.Handler{"trusted": trusted, "public": public} {
		c, _ := connectMCP(t, handler)

		text, isErr := callTool(t, c, "query", map[string]any{"operation": "resources.read", "args": map[string]any{"uri": skill.URI}})
		require.False(t, isErr, "%s: %s", name, text)
		require.Equal(t, string(skill.content), text, name)

		text, isErr = callTool(t, c, "query", map[string]any{"operation": "resources.read", "args": map[string]any{"uri": "skill://other/SKILL.md"}})
		require.True(t, isErr, "%s: %s", name, text)
	}
}
