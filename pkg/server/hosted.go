package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/ethpandaops/panda/internal/version"
	"github.com/ethpandaops/panda/modules/clickhouse"
	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
	"github.com/ethpandaops/panda/pkg/serverapi"
	"github.com/ethpandaops/panda/pkg/types"
)

const (
	hostedResultLimit        = 60_000
	hostedSearchLimit        = 12
	hostedRequestBodyLimit   = 1 << 20
	hostedProxyResponseLimit = 4 << 20
)

type hostedArg struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Required    bool   `json:"required,omitempty"`
	Description string `json:"description,omitempty"`
}

type hostedOperation struct {
	ID      string      `json:"id"`
	Summary string      `json:"summary"`
	Args    []hostedArg `json:"args,omitempty"`
	Trigger bool        `json:"-"`
	run     func(s *service, r *http.Request, args map[string]any) (*httptest.ResponseRecorder, error)
}

func arg(name, typ, description string) hostedArg {
	return hostedArg{Name: name, Type: typ, Description: description}
}

func required(name, typ, description string) hostedArg {
	return hostedArg{Name: name, Type: typ, Required: true, Description: description}
}

var (
	argDatasource = required("datasource", "string", "Datasource name from datasources.list")
	argNetwork    = required("network", "string", "Network name, e.g. mainnet, hoodi, or a devnet")
	argNodeNet    = required("network", "string", "Network name from ethnode.list_networks")
	argInstance   = required("instance", "string", "Node instance name from ethnode.list_networks")
	argFork       = arg("fork", "string", "Fork name; defaults to the latest")
)

var hostedOperations = []hostedOperation{
	{ID: "datasources.list", Summary: "List the datasources you can query, with descriptions", run: runProxyGet("/datasources")},
	{ID: "resources.list", Summary: "List readable docs: datasets, table schemas, guides and runbooks", run: runResourceList},
	{ID: "resources.read", Summary: "Read a doc by URI; ClickHouse tables are listed at clickhouse://tables/<datasource> and described at clickhouse://tables/<datasource>/<database>/<table>", Args: []hostedArg{required("uri", "string", "Resource URI from resources.list")}, run: runResourceRead},
	{ID: "clickhouse.query", Summary: "Run a read-only ClickHouse SQL query; returns tab-separated rows with a header", Args: []hostedArg{argDatasource, required("sql", "string", "SQL; filter by partition keys and add LIMIT"), arg("parameters", "object", "Query parameters, referenced as {name:Type} in the SQL")}},
	{ID: "prometheus.query", Summary: "Run an instant PromQL query", Args: []hostedArg{argDatasource, required("query", "string", "PromQL"), arg("time", "string", "RFC3339 or unix time; defaults to now")}},
	{ID: "prometheus.query_range", Summary: "Run a PromQL range query", Args: []hostedArg{argDatasource, required("query", "string", "PromQL"), required("start", "string", "RFC3339, unix time or relative like now-1h"), required("end", "string", "RFC3339, unix time or now"), required("step", "string", "Resolution, e.g. 30s or 5m")}},
	{ID: "prometheus.get_labels", Summary: "List Prometheus label names", Args: []hostedArg{argDatasource}},
	{ID: "prometheus.get_label_values", Summary: "List values of a Prometheus label", Args: []hostedArg{argDatasource, required("label", "string", "Label name")}},
	{ID: "loki.query", Summary: "Run a LogQL range query", Args: []hostedArg{argDatasource, required("query", "string", "LogQL"), arg("start", "string", "Start time"), arg("end", "string", "End time"), arg("limit", "integer", "Max lines"), arg("direction", "string", "forward or backward")}},
	{ID: "network.list", Summary: "List Ethereum networks and devnets", Args: []hostedArg{arg("active", "boolean", "Only active networks"), arg("devnets_only", "boolean", "Only devnets")}},
	{ID: "network.get", Summary: "Get a network's endpoints, forks and links", Args: []hostedArg{argNetwork}},
	{ID: "dora.list_networks", Summary: "List networks with a Dora explorer"},
	{ID: "dora.get_network_overview", Summary: "Get a network's current epoch, finality and validator counts from Dora", Args: []hostedArg{argNetwork}},
	{ID: "dora.get_validator", Summary: "Look up a validator in Dora", Args: []hostedArg{argNetwork, required("index_or_pubkey", "string", "Validator index or public key")}},
	{ID: "dora.get_slot", Summary: "Look up a slot in Dora", Args: []hostedArg{argNetwork, required("slot_or_hash", "string", "Slot number or block root")}},
	{ID: "dora.get_epoch", Summary: "Look up an epoch in Dora", Args: []hostedArg{argNetwork, required("epoch", "string", "Epoch number")}},
	{ID: "specs.get_constant", Summary: "Get a consensus-spec constant or preset value", Args: []hostedArg{required("name", "string", "Constant name, e.g. SLOTS_PER_EPOCH"), argFork}},
	{ID: "specs.list_constants", Summary: "List consensus-spec constants", Args: []hostedArg{arg("prefix", "string", "Name prefix filter"), argFork}},
	{ID: "specs.get_spec", Summary: "Read a consensus-spec document", Args: []hostedArg{required("topic", "string", "Spec topic, e.g. beacon-chain or fork-choice"), argFork}},
	{ID: "ethnode.list_networks", Summary: "List networks and node instances you can read"},
	{ID: "ethnode.get_node_syncing", Summary: "Get a beacon node's sync status", Args: []hostedArg{argNodeNet, argInstance}},
	{ID: "ethnode.get_finality_checkpoints", Summary: "Get finality checkpoints from a beacon node", Args: []hostedArg{argNodeNet, argInstance, arg("state_id", "string", "State id; defaults to head")}},
	{ID: "ethnode.get_peer_count", Summary: "Get a beacon node's peer count", Args: []hostedArg{argNodeNet, argInstance}},
	{ID: "ethnode.eth_block_number", Summary: "Get an execution node's latest block number", Args: []hostedArg{argNodeNet, argInstance}},
	{ID: "cbt.list_networks", Summary: "List networks with CBT transformations"},
	{ID: "cbt.list_models", Summary: "List CBT models for a network", Args: []hostedArg{argNetwork}},
	{ID: "workflows.list", Summary: "List the GitHub workflows you may start, with their inputs", run: runWorkflowList},
	{ID: "workflows.run_status", Summary: "Get the status of a workflow run", Args: []hostedArg{required("workflow", "string", "Workflow id"), required("run_id", "integer", "Run id from workflows.dispatch")}, run: runWorkflowStatus},
	{ID: "workflows.dispatch", Summary: "Start an allowlisted GitHub workflow", Args: []hostedArg{required("workflow", "string", "Workflow id from workflows.list"), arg("inputs", "object", "Workflow inputs as listed by workflows.list")}, Trigger: true, run: runWorkflowDispatch},
}

func hostedOperationByID(id string) (hostedOperation, bool) {
	for _, op := range hostedOperations {
		if op.ID == id {
			return op, true
		}
	}

	return hostedOperation{}, false
}

func runProxyGet(path string) func(*service, *http.Request, map[string]any) (*httptest.ResponseRecorder, error) {
	return func(s *service, r *http.Request, _ map[string]any) (*httptest.ResponseRecorder, error) {
		data, status, headers, err := s.proxyRequest(r.Context(), http.MethodGet, path, nil, nil)
		if err != nil {
			return nil, err
		}

		rec := httptest.NewRecorder()
		writePassthroughResponse(rec, status, headers.Get("Content-Type"), data)

		return rec, nil
	}
}

func runWorkflowList(s *service, r *http.Request, _ map[string]any) (*httptest.ResponseRecorder, error) {
	rec := httptest.NewRecorder()
	s.handleAPIWorkflowList(rec, r)

	return rec, nil
}

func runWorkflowJSON(handler func(*service, http.ResponseWriter, *http.Request)) func(*service, *http.Request, map[string]any) (*httptest.ResponseRecorder, error) {
	return func(s *service, r *http.Request, args map[string]any) (*httptest.ResponseRecorder, error) {
		body, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}

		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "/", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}

		rec := httptest.NewRecorder()
		handler(s, rec, req)

		return rec, nil
	}
}

var (
	runWorkflowStatus   = runWorkflowJSON((*service).handleAPIWorkflowRunStatus)
	runWorkflowDispatch = runWorkflowJSON((*service).handleAPIWorkflowDispatch)
)

func runResourceList(s *service, r *http.Request, _ map[string]any) (*httptest.ResponseRecorder, error) {
	rec := httptest.NewRecorder()
	s.handleAPIListResources(rec, r)

	return rec, nil
}

func runResourceRead(s *service, r *http.Request, args map[string]any) (*httptest.ResponseRecorder, error) {
	uri, _ := args["uri"].(string)
	uri = strings.TrimSpace(uri)
	ctx := r.Context()
	rec := httptest.NewRecorder()

	switch {
	case strings.HasPrefix(uri, "datasources://"):
		s.readCallerDatasources(ctx, rec, strings.TrimPrefix(uri, "datasources://"))

		return rec, nil
	case strings.HasPrefix(uri, "clickhouse://"):
		name, ok := clickhouse.SchemaDatasource(uri)
		if !ok {
			writeAPIError(rec, http.StatusBadRequest, "ClickHouse schema URIs look like clickhouse://tables/<datasource>[/<database>[/<table>]]")

			return rec, nil
		}

		datasources, status, err := s.callerDatasources(ctx)
		if err != nil {
			writeAPIError(rec, status, err.Error())

			return rec, nil
		}

		if !slices.ContainsFunc(datasources.ClickHouseInfo, func(info types.DatasourceInfo) bool { return info.Name == name }) {
			writeAPIError(rec, http.StatusNotFound, fmt.Sprintf("ClickHouse datasource %q is not one you can read; list yours with datasources.list", name))

			return rec, nil
		}

		ctx = clickhouse.WithSchemaQuery(ctx, s.callerClickHouseQuery)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/?uri="+url.QueryEscape(uri), nil)
	if err != nil {
		return nil, err
	}

	s.handleAPIReadResource(rec, req)

	return rec, nil
}

func (s *service) callerDatasources(ctx context.Context) (proxy.DatasourcesResponse, int, error) {
	var datasources proxy.DatasourcesResponse

	data, status, _, err := s.proxyRequest(ctx, http.MethodGet, "/datasources", nil, nil)
	if err != nil {
		return datasources, status, err
	}

	if status != http.StatusOK {
		return datasources, status, fmt.Errorf("listing your datasources failed (%d): %s", status, strings.TrimSpace(string(data)))
	}

	if err := json.Unmarshal(data, &datasources); err != nil {
		return datasources, http.StatusBadGateway, fmt.Errorf("decoding datasources: %w", err)
	}

	return datasources, http.StatusOK, nil
}

func (s *service) readCallerDatasources(ctx context.Context, w http.ResponseWriter, kind string) {
	datasources, status, err := s.callerDatasources(ctx)
	if err != nil {
		writeAPIError(w, status, err.Error())

		return
	}

	matched := []types.DatasourceInfo{}

	for _, info := range slices.Concat(datasources.ClickHouseInfo, datasources.PrometheusInfo, datasources.LokiInfo, datasources.BenchmarkoorInfo) {
		if kind == "list" || info.Type == kind {
			matched = append(matched, info)
		}
	}

	writeJSON(w, http.StatusOK, serverapi.DatasourcesResponse{Datasources: matched})
}

func (s *service) callerClickHouseQuery(ctx context.Context, datasource, sql string, params url.Values) ([]byte, error) {
	body, status, _, err := s.proxyDatasourceRequest(
		ctx,
		"clickhouse",
		datasource,
		http.MethodPost,
		"/clickhouse/?"+params.Encode(),
		strings.NewReader(sql),
		http.Header{
			handlers.DatasourceHeader: []string{datasource},
			"Content-Type":            []string{"text/plain"},
		},
	)
	if err != nil {
		return nil, err
	}

	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("query failed (%d): %s", status, strings.TrimSpace(string(body)))
	}

	return body, nil
}

func (s *service) runHostedOperation(ctx context.Context, op hostedOperation, args map[string]any) (*httptest.ResponseRecorder, error) {
	if args == nil {
		args = map[string]any{}
	}

	if op.run != nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
		if err != nil {
			return nil, err
		}

		return op.run(s, req, args)
	}

	body, err := json.Marshal(map[string]any{"args": args})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/operations/"+op.ID, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	rec := httptest.NewRecorder()
	if !s.dispatchOperation(op.ID, rec, req) {
		return nil, fmt.Errorf("operation %q is not available on this server", op.ID)
	}

	return rec, nil
}

func (s *service) callHostedOperation(ctx context.Context, id string, args map[string]any, trigger bool) (int, string, error) {
	caller, ok := hosted.CallerFrom(ctx)
	if !ok {
		return http.StatusUnauthorized, "", fmt.Errorf("not authenticated")
	}

	op, found := hostedOperationByID(id)

	switch {
	case !found:
		return http.StatusNotFound, "", fmt.Errorf("unknown operation %q; use search to find operations", id)
	case op.Trigger != trigger && trigger:
		return http.StatusBadRequest, "", fmt.Errorf("%s has no side effects; use the query tool", id)
	case op.Trigger != trigger:
		return http.StatusBadRequest, "", fmt.Errorf("%s has side effects; use the trigger tool", id)
	case op.Trigger && !caller.Can(proxy.ScopeTrigger):
		hosted.RecordUse(ctx, false, true)

		return http.StatusForbidden, "", fmt.Errorf("this connection may not start workflows; ask your person to allow it on their connections page")
	case !op.Trigger && !caller.Can(proxy.ScopeRead):
		hosted.RecordUse(ctx, false, true)

		return http.StatusForbidden, "", fmt.Errorf("this connection may not read data; ask your person to allow it on their connections page")
	}

	rec, err := s.runHostedOperation(ctx, op, args)
	if err != nil {
		hosted.RecordUse(ctx, true, false)

		return http.StatusBadGateway, "", err
	}

	hosted.RecordUse(ctx, rec.Code >= 400 && rec.Code != http.StatusForbidden, rec.Code == http.StatusForbidden)

	body := rec.Body.String()
	if len(body) > hostedResultLimit {
		body = body[:hostedResultLimit] + fmt.Sprintf("\n\n[truncated: the result was %d bytes; narrow the query or add LIMIT]", rec.Body.Len())
	}

	if rec.Code >= 400 {
		var apiErr struct {
			Error string `json:"error"`
		}

		if json.Unmarshal(rec.Body.Bytes(), &apiErr) == nil && apiErr.Error != "" {
			body = apiErr.Error
		}

		return rec.Code, "", fmt.Errorf("%s", strings.TrimSpace(body))
	}

	return rec.Code, body, nil
}

type hostedSearchResult struct {
	Operations []hostedSearchOperation `json:"operations"`
	Examples   any                     `json:"examples,omitempty"`
	Note       string                  `json:"note,omitempty"`
}

type hostedSearchOperation struct {
	hostedOperation
	Tool string `json:"tool"`
}

func (s *service) hostedSearch(caller *hosted.Caller, query string) hostedSearchResult {
	words := strings.Fields(strings.ToLower(query))

	type scored struct {
		op    hostedOperation
		score int
	}

	var matches []scored

	for _, op := range hostedOperations {
		if op.Trigger && !caller.Can(proxy.ScopeTrigger) {
			continue
		}

		text := strings.ToLower(op.ID + " " + op.Summary)
		score := 0

		for _, w := range words {
			if strings.Contains(text, w) {
				score++
			}
		}

		if score > 0 || len(words) == 0 {
			matches = append(matches, scored{op, score})
		}
	}

	sort.SliceStable(matches, func(i, j int) bool { return matches[i].score > matches[j].score })

	result := hostedSearchResult{Operations: []hostedSearchOperation{}}

	for i, m := range matches {
		if i == hostedSearchLimit {
			break
		}

		tool := "query"
		if m.op.Trigger {
			tool = "trigger"
		}

		result.Operations = append(result.Operations, hostedSearchOperation{hostedOperation: m.op, Tool: tool})
	}

	if query != "" && s.searchService != nil {
		if examples, err := s.searchService.SearchExamples(query, "", "", 5); err == nil {
			result.Examples = examples
		} else {
			result.Note = "Example search is unavailable; read table schemas with resources.read."
		}
	}

	return result
}

const hostedInstructions = `panda gives you Ethereum data as the person who connected you.
Call search first: it returns operation ids with their arguments, plus example queries.
Run read operations with query and, when allowed, operations with side effects with trigger.
Before writing SQL, read the table schema with resources.read.`

func (s *service) buildHostedMCP() http.Handler {
	srv := mcpserver.NewMCPServer("panda", version.Version,
		mcpserver.WithToolCapabilities(false),
		mcpserver.WithInstructions(hostedInstructions),
		mcpserver.WithToolFilter(func(ctx context.Context, tools []mcp.Tool) []mcp.Tool {
			if caller, ok := hosted.CallerFrom(ctx); ok && caller.Can(proxy.ScopeTrigger) {
				return tools
			}

			return slices.DeleteFunc(tools, func(t mcp.Tool) bool { return t.Name == "trigger" })
		}),
	)

	srv.AddTool(mcp.NewTool("search",
		mcp.WithTitleAnnotation("Search panda"),
		mcp.WithDescription("Find operations, their arguments and example queries for a task."),
		mcp.WithString("query", mcp.Required(), mcp.Description("What you need, e.g. 'blocks proposed per client' or 'validator balance'")),
		mcp.WithReadOnlyHintAnnotation(true), mcp.WithDestructiveHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		caller, ok := hosted.CallerFrom(ctx)
		if !ok {
			return mcp.NewToolResultError("not authenticated"), nil
		}

		hosted.RecordUse(ctx, false, false)

		data, _ := json.MarshalIndent(s.hostedSearch(caller, req.GetString("query", "")), "", "  ")

		return mcp.NewToolResultText(string(data)), nil
	})

	operationTool := func(name, title, description string, trigger bool) {
		srv.AddTool(mcp.NewTool(name,
			mcp.WithTitleAnnotation(title),
			mcp.WithDescription(description),
			mcp.WithString("operation", mcp.Required(), mcp.Description("Operation id from search")),
			mcp.WithObject("args", mcp.Description("The operation's arguments, as listed by search")),
			mcp.WithReadOnlyHintAnnotation(!trigger), mcp.WithDestructiveHintAnnotation(trigger), mcp.WithOpenWorldHintAnnotation(false),
		), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args, _ := req.GetArguments()["args"].(map[string]any)

			_, body, err := s.callHostedOperation(ctx, req.GetString("operation", ""), args, trigger)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}

			return mcp.NewToolResultText(body), nil
		})
	}

	operationTool("query", "Run a read operation", "Run a read-only panda operation found with search.", false)
	operationTool("trigger", "Run an action", "Run a panda operation with side effects, such as starting a workflow.", true)

	return mcpserver.NewStreamableHTTPServer(srv,
		mcpserver.WithStateLess(true),
		mcpserver.WithHTTPContextFunc(func(ctx context.Context, r *http.Request) context.Context {
			return hosted.CarryCaller(ctx, r.Context())
		}),
	)
}

func (s *service) handleHostedSearch(w http.ResponseWriter, r *http.Request) {
	caller, _ := hosted.CallerFrom(r.Context())
	hosted.RecordUse(r.Context(), false, false)
	writeJSON(w, http.StatusOK, s.hostedSearch(caller, r.URL.Query().Get("q")))
}

func (s *service) handleHostedOperation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Args map[string]any `json:"args"`
	}

	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeAPIError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body is larger than %d bytes", hostedRequestBodyLimit))
				return
			}

			writeAPIError(w, http.StatusBadRequest, "body must be JSON {\"args\": {...}}")
			return
		}
	}

	id := chi.URLParam(r, "operationID")

	op, found := hostedOperationByID(id)

	status, body, err := s.callHostedOperation(r.Context(), id, req.Args, found && op.Trigger)
	if err != nil {
		if status == http.StatusForbidden {
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope"`)
		}

		writeAPIError(w, status, err.Error())

		return
	}

	contentType := "application/json"
	if !json.Valid([]byte(body)) {
		contentType = "text/plain; charset=utf-8"
	}

	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func (s *service) buildHostedHandler() http.Handler {
	r := chi.NewRouter()

	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	r.Get("/ready", func(w http.ResponseWriter, _ *http.Request) {
		if s.proxyService == nil || !s.proxyService.Ready() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("not ready"))

			return
		}

		_, _ = w.Write([]byte("ready"))
	})

	s.mountHostedAgentRoutes(r, s.hosted.AgentMiddleware)
	s.hosted.Routes(r)

	return r
}

func (s *service) mountHostedAgentRoutes(r chi.Router, authenticate func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(limitRequestBody(hostedRequestBodyLimit), authenticate)
		r.Handle("/mcp", s.buildHostedMCP())
		r.Get("/api/v1/search", s.handleHostedSearch)
		r.Post("/api/v1/operations/{operationID}", s.handleHostedOperation)
	})
}

func limitRequestBody(limit int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > limit {
				writeAPIError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body is larger than %d bytes", limit))
				return
			}

			r.Body = http.MaxBytesReader(w, r.Body, limit)
			next.ServeHTTP(w, r)
		})
	}
}
