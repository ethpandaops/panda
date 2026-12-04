package server

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/resource"
	"github.com/ethpandaops/panda/pkg/searchsvc"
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

func localMCPHandler(svc *service) http.Handler {
	svc.buildLocalMCP()

	return svc.buildLocalHandler()
}

func hostedMCPHandler(svc *service) http.Handler {
	r := chi.NewRouter()
	svc.mountHostedAgentRoutes(r, func(next http.Handler) http.Handler { return next })

	return r
}

func connectMCP(t *testing.T, handler http.Handler) (*client.Client, *mcp.InitializeResult) {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	c, err := client.NewStreamableHttpClient(srv.URL + "/mcp")
	if err != nil {
		t.Fatalf("creating MCP client: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("starting MCP client: %v", err)
	}

	init, err := c.Initialize(context.Background(), mcp.InitializeRequest{Params: mcp.InitializeParams{
		ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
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
		t.Fatalf("hosted tools without the trigger scope = %v, want search and query", hosted)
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

	if len(result.Operations) == 0 || result.Operations[0].ID != "clickhouse.query" || result.Operations[0].Tool != "query" || len(result.Operations[0].Args) == 0 {
		t.Fatalf("operations = %+v, want clickhouse.query with its args first", result.Operations)
	}

	if result.Examples == nil || len(result.Examples.Results) != 1 || result.Runbooks == nil || len(result.Runbooks.Results) != 1 {
		t.Fatalf("knowledge = examples %+v, runbooks %+v, want one of each", result.Examples, result.Runbooks)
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
