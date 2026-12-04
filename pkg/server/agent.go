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

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/ethpandaops/panda/internal/version"
	"github.com/ethpandaops/panda/modules/clickhouse"
	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/searchsvc"
)

const (
	agentResultLimit     = 60_000
	operationSearchLimit = 12
)

type operationArg struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Required    bool     `json:"required,omitempty"`
	Description string   `json:"description,omitempty"`
	Enum        []string `json:"enum,omitempty"`
}

type resourceKind int

const (
	resourcePublic resourceKind = iota
	resourceDatasource
	resourceNode
	resourceWorkflow
	resourceFeature
)

type catalogOperation struct {
	ID           string         `json:"id"`
	Summary      string         `json:"summary"`
	Args         []operationArg `json:"args,omitempty"`
	Trigger      bool           `json:"-"`
	run          func(s *service, r *http.Request, args map[string]any) (*httptest.ResponseRecorder, error)
	resource     resourceKind
	resourceName string
}

func datasourceOp(typ string, op catalogOperation) catalogOperation {
	op.resource, op.resourceName = resourceDatasource, typ

	return op
}

func nodeOp(op catalogOperation) catalogOperation {
	op.resource = resourceNode

	return op
}

func workflowOp(op catalogOperation) catalogOperation {
	op.resource = resourceWorkflow

	return op
}

func featureOp(feature string, op catalogOperation) catalogOperation {
	op.resource, op.resourceName = resourceFeature, feature

	return op
}

func arg(name, typ, description string) operationArg {
	return operationArg{Name: name, Type: typ, Description: description}
}

func required(name, typ, description string) operationArg {
	return operationArg{Name: name, Type: typ, Required: true, Description: description}
}

var (
	argDatasource = required("datasource", "string", "Datasource name from datasources.list")
	argNetwork    = required("network", "string", "Network name, e.g. mainnet, hoodi, or a devnet")
	argNodeNet    = required("network", "string", "Network name from ethnode.list_networks")
	argInstance   = required("instance", "string", "Node instance name from ethnode.list_networks")
	argFork       = arg("fork", "string", "Fork name; defaults to the latest")
	argWorkflow   = required("workflow", "string", "Workflow id from workflows.list")
)

var operationCatalog = []catalogOperation{
	{ID: "datasources.list", Summary: "List the datasources you can query, with descriptions", run: runDatasourceList},
	{ID: "resources.list", Summary: "List readable docs: datasets, table schemas, guides and runbooks", run: runResourceList},
	{ID: "resources.read", Summary: "Read a doc by URI; ClickHouse tables are listed at clickhouse://tables/<datasource> and described at clickhouse://tables/<datasource>/<database>/<table>", Args: []operationArg{required("uri", "string", "Resource URI from resources.list")}, run: runResourceRead},
	datasourceOp("clickhouse", catalogOperation{ID: "clickhouse.query", Summary: "Run a read-only ClickHouse SQL query; returns tab-separated rows with a header", Args: []operationArg{argDatasource, required("sql", "string", "SQL; filter by partition keys and add LIMIT"), arg("parameters", "object", "Query parameters, referenced as {name:Type} in the SQL")}}),
	datasourceOp("prometheus", catalogOperation{ID: "prometheus.query", Summary: "Run an instant PromQL query", Args: []operationArg{argDatasource, required("query", "string", "PromQL"), arg("time", "string", "RFC3339 or unix time; defaults to now")}}),
	datasourceOp("prometheus", catalogOperation{ID: "prometheus.query_range", Summary: "Run a PromQL range query", Args: []operationArg{argDatasource, required("query", "string", "PromQL"), required("start", "string", "RFC3339, unix time or relative like now-1h"), required("end", "string", "RFC3339, unix time or now"), required("step", "string", "Resolution, e.g. 30s or 5m")}}),
	datasourceOp("prometheus", catalogOperation{ID: "prometheus.get_labels", Summary: "List Prometheus label names", Args: []operationArg{argDatasource}}),
	datasourceOp("prometheus", catalogOperation{ID: "prometheus.get_label_values", Summary: "List values of a Prometheus label", Args: []operationArg{argDatasource, required("label", "string", "Label name")}}),
	datasourceOp("loki", catalogOperation{ID: "loki.query", Summary: "Run a LogQL range query", Args: []operationArg{argDatasource, required("query", "string", "LogQL"), arg("start", "string", "Start time"), arg("end", "string", "End time"), arg("limit", "integer", "Max lines"), arg("direction", "string", "forward or backward")}}),
	{ID: "network.list", Summary: "List Ethereum networks and devnets", Args: []operationArg{arg("active", "boolean", "Only active networks"), arg("devnets_only", "boolean", "Only devnets")}},
	{ID: "network.get", Summary: "Get a network's endpoints, forks and links", Args: []operationArg{argNetwork}},
	{ID: "dora.list_networks", Summary: "List networks with a Dora explorer"},
	{ID: "dora.get_network_overview", Summary: "Get a network's current epoch, finality and validator counts from Dora", Args: []operationArg{argNetwork}},
	{ID: "dora.get_validator", Summary: "Look up a validator in Dora", Args: []operationArg{argNetwork, required("index_or_pubkey", "string", "Validator index or public key")}},
	{ID: "dora.get_slot", Summary: "Look up a slot in Dora", Args: []operationArg{argNetwork, required("slot_or_hash", "string", "Slot number or block root")}},
	{ID: "dora.get_epoch", Summary: "Look up an epoch in Dora", Args: []operationArg{argNetwork, required("epoch", "string", "Epoch number")}},
	{ID: "specs.get_constant", Summary: "Get a consensus-spec constant or preset value", Args: []operationArg{required("name", "string", "Constant name, e.g. SLOTS_PER_EPOCH"), argFork}},
	{ID: "specs.list_constants", Summary: "List consensus-spec constants", Args: []operationArg{arg("prefix", "string", "Name prefix filter"), argFork}},
	{ID: "specs.get_spec", Summary: "Read a consensus-spec document", Args: []operationArg{required("topic", "string", "Spec topic, e.g. beacon-chain or fork-choice"), argFork}},
	nodeOp(catalogOperation{ID: "ethnode.list_networks", Summary: "List networks and node instances you can read"}),
	nodeOp(catalogOperation{ID: "ethnode.get_node_syncing", Summary: "Get a beacon node's sync status", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.get_finality_checkpoints", Summary: "Get finality checkpoints from a beacon node", Args: []operationArg{argNodeNet, argInstance, arg("state_id", "string", "State id; defaults to head")}}),
	nodeOp(catalogOperation{ID: "ethnode.get_peer_count", Summary: "Get a beacon node's peer count", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.eth_block_number", Summary: "Get an execution node's latest block number", Args: []operationArg{argNodeNet, argInstance}}),
	{ID: "cbt.list_networks", Summary: "List networks with CBT transformations"},
	{ID: "cbt.list_models", Summary: "List CBT models for a network", Args: []operationArg{argNetwork}},
	workflowOp(catalogOperation{ID: "workflows.list", Summary: "List the GitHub workflows you may start, with their inputs", run: runWorkflowList}),
	workflowOp(catalogOperation{ID: "workflows.run_status", Summary: "Get the status of a workflow run", Args: []operationArg{argWorkflow, required("run_id", "integer", "Run id from workflows.dispatch")}, run: runWorkflowStatus}),
	workflowOp(catalogOperation{ID: "workflows.dispatch", Summary: "Start an allowlisted GitHub workflow", Args: []operationArg{argWorkflow, arg("inputs", "object", "Workflow inputs as listed by workflows.list")}, Trigger: true, run: runWorkflowDispatch}),
	featureOp(proxy.FeatureFaucet, catalogOperation{ID: "evm.faucet_start", Summary: "Start a faucet claim of test ETH to an address on a testnet or devnet; returns a job to follow with evm.faucet_status", Args: []operationArg{argNetwork, required("address", "string", "0x-prefixed address to fund"), arg("amount_wei", "string", "Exact payout as decimal wei; defaults to the faucet minimum"), arg("request_id", "string", "Your id for this claim; retrying with it returns the same job instead of starting another")}, Trigger: true}),
	featureOp(proxy.FeatureFaucet, catalogOperation{ID: "evm.faucet_status", Summary: "Get a faucet claim's progress, claim transaction and receipt", Args: []operationArg{required("job_id", "string", "Job id from evm.faucet_start")}}),
	featureOp(proxy.FeatureUploads, catalogOperation{ID: "uploads.create", Summary: "Upload a file (report, chart, notes) as a private preview; your person makes it public from the preview page", Args: []operationArg{required("name", "string", "File name with extension, e.g. report.html or notes.md; markdown is rendered to HTML"), required("content", "string", "The file's content"), arg("encoding", "string", "base64 when content is base64-encoded binary, e.g. an image")}, Trigger: true, run: runUploadCreate}),
}

func catalogOperationByID(id string) (catalogOperation, bool) {
	for _, op := range operationCatalog {
		if op.ID == id {
			return op, true
		}
	}

	return catalogOperation{}, false
}

func runDatasourceList(s *service, r *http.Request, _ map[string]any) (*httptest.ResponseRecorder, error) {
	rec := httptest.NewRecorder()

	if s.delegatedHeaders == nil {
		s.handleAPIDatasources(rec, r)

		return rec, nil
	}

	data, status, headers, err := s.proxyRequest(r.Context(), http.MethodGet, "/datasources", nil, nil)
	if err != nil {
		return nil, err
	}

	writePassthroughResponse(rec, status, headers.Get("Content-Type"), data)

	return rec, nil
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

	if s.delegatedHeaders != nil {
		var handled bool
		if ctx, handled = s.callerResourceContext(ctx, rec, uri); handled {
			return rec, nil
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/?uri="+url.QueryEscape(uri), nil)
	if err != nil {
		return nil, err
	}

	s.handleAPIReadResource(rec, req)

	return rec, nil
}

func (s *service) runCatalogOperation(ctx context.Context, op catalogOperation, args map[string]any) (*httptest.ResponseRecorder, error) {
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

type agentCaller struct {
	conn *hosted.Caller
}

type agentCallerFunc func(context.Context) (agentCaller, bool)

func hostedAgentCaller(ctx context.Context) (agentCaller, bool) {
	conn, ok := hosted.CallerFrom(ctx)

	return agentCaller{conn: conn}, ok && conn != nil
}

func localAgentCaller(context.Context) (agentCaller, bool) {
	return agentCaller{}, true
}

func (c agentCaller) offered(op catalogOperation) bool {
	if c.conn == nil {
		return true
	}

	p := c.conn.Permissions

	switch op.resource {
	case resourceDatasource:
		return p.DatasourceOfType(op.resourceName)
	case resourceNode:
		return p.NodeRead()
	case resourceWorkflow:
		return len(p.Workflows) > 0
	case resourceFeature:
		return p.Feature(op.resourceName)
	default:
		return true
	}
}

func (c agentCaller) canTrigger() bool {
	return c.conn == nil || c.conn.Permissions.Actions()
}

const askYourPerson = "ask your person to allow it on their connections page"

func (c agentCaller) refusal(op catalogOperation, args map[string]any) string {
	if c.conn == nil {
		return ""
	}

	p := c.conn.Permissions

	if !c.offered(op) {
		switch op.resource {
		case resourceDatasource:
			return fmt.Sprintf("this connection may not query %s datasources; %s", op.resourceName, askYourPerson)
		case resourceNode:
			return "this connection may not read Ethereum nodes; " + askYourPerson
		case resourceWorkflow:
			return "this connection may not use workflows; " + askYourPerson
		default:
			return fmt.Sprintf("this connection may not use %s; %s", op.resourceName, askYourPerson)
		}
	}

	typ, name := op.resourceName, stringArg(args, "datasource")
	if op.ID == "resources.read" {
		typ = "clickhouse"
		name, _ = clickhouse.SchemaDatasource(strings.TrimSpace(stringArg(args, "uri")))
	} else if op.resource != resourceDatasource {
		name = ""
	}

	if name != "" && !p.Datasource(typ+"/"+name) {
		return fmt.Sprintf("this connection may not query %s datasource %q; it may query %s. To use another, %s",
			typ, name, orNone(p.DatasourcesOfType(typ)), askYourPerson)
	}

	if workflow := stringArg(args, "workflow"); op.resource == resourceWorkflow && workflow != "" && !p.Workflow(workflow) {
		return fmt.Sprintf("this connection may not use workflow %q; it may use %s. To use another, %s",
			workflow, orNone(p.Workflows), askYourPerson)
	}

	return ""
}

func (c agentCaller) narrowed(op catalogOperation) catalogOperation {
	if c.conn == nil {
		return op
	}

	p := c.conn.Permissions
	op.Args = slices.Clone(op.Args)

	for i, a := range op.Args {
		switch {
		case a.Name == "datasource" && op.resource == resourceDatasource && !p.AllData:
			op.Args[i].Enum = p.DatasourcesOfType(op.resourceName)
		case a.Name == "workflow" && op.resource == resourceWorkflow:
			op.Args[i].Enum = slices.Clone(p.Workflows)
		}
	}

	return op
}

func stringArg(args map[string]any, name string) string {
	v, _ := args[name].(string)

	return v
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}

	return strings.Join(names, ", ")
}

func (c agentCaller) recordUse(ctx context.Context, failed, denied bool) {
	if c.conn != nil {
		hosted.RecordUse(ctx, failed, denied)
	}
}

func (s *service) callOperation(ctx context.Context, caller agentCaller, id string, args map[string]any, trigger bool) (int, string, error) {
	op, found := catalogOperationByID(id)

	switch {
	case !found:
		return http.StatusNotFound, "", fmt.Errorf("unknown operation %q; use search to find operations", id)
	case op.Trigger != trigger && trigger:
		return http.StatusBadRequest, "", fmt.Errorf("%s has no side effects; use the query tool", id)
	case op.Trigger != trigger:
		return http.StatusBadRequest, "", fmt.Errorf("%s has side effects; use the trigger tool", id)
	}

	if reason := caller.refusal(op, args); reason != "" {
		caller.recordUse(ctx, false, true)

		return http.StatusForbidden, "", errors.New(reason)
	}

	rec, err := s.runCatalogOperation(ctx, op, args)
	if err != nil {
		caller.recordUse(ctx, true, false)

		return http.StatusBadGateway, "", err
	}

	caller.recordUse(ctx, rec.Code >= 400 && rec.Code != http.StatusForbidden, rec.Code == http.StatusForbidden)

	body := rec.Body.String()
	if len(body) > agentResultLimit {
		body = body[:agentResultLimit] + fmt.Sprintf("\n\n[truncated: the result was %d bytes; narrow the query or add LIMIT]", rec.Body.Len())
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

type agentSearchRequest struct {
	Query    string
	Type     string
	Category string
	Dataset  string
	Tag      string
	Status   string
	Fork     string
	Limit    int
}

type agentSearchResult struct {
	Operations []agentSearchOperation            `json:"operations"`
	Examples   *searchsvc.SearchExamplesResponse `json:"examples,omitempty"`
	Runbooks   *searchsvc.SearchRunbooksResponse `json:"runbooks,omitempty"`
	EIPs       *searchsvc.SearchEIPsResponse     `json:"eips,omitempty"`
	Specs      *searchsvc.SearchSpecsResponse    `json:"specs,omitempty"`
	Note       string                            `json:"note,omitempty"`
}

type agentSearchOperation struct {
	catalogOperation
	Tool string `json:"tool"`
}

const knowledgeUnavailable = "Search over examples, runbooks, EIPs and consensus specs is unavailable; list docs with resources.list and read them with resources.read."

func (s *service) agentSearch(caller agentCaller, req agentSearchRequest) (agentSearchResult, error) {
	searchType := ""

	if req.Type != "" {
		normalized, err := searchsvc.NormalizeSearchType(req.Type)
		if err != nil {
			return agentSearchResult{}, err
		}

		searchType = normalized
	}

	for _, filter := range []struct{ name, value, searchType string }{
		{"category", req.Category, searchsvc.SearchTypeExamples},
		{"dataset", req.Dataset, searchsvc.SearchTypeExamples},
		{"tag", req.Tag, searchsvc.SearchTypeRunbooks},
		{"status", req.Status, searchsvc.SearchTypeEIPs},
		{"fork", req.Fork, searchsvc.SearchTypeConsensusSpecs},
	} {
		if filter.value != "" && filter.searchType != searchType {
			return agentSearchResult{}, fmt.Errorf("%s is only supported with type=%q", filter.name, filter.searchType)
		}
	}

	result := agentSearchResult{Operations: searchOperations(caller, req.Query)}

	if req.Query != "" {
		s.searchKnowledge(&result, req, searchType)
	}

	return result, nil
}

func searchOperations(caller agentCaller, query string) []agentSearchOperation {
	words := strings.Fields(strings.ToLower(query))

	type scored struct {
		op    catalogOperation
		score int
	}

	var matches []scored

	for _, op := range operationCatalog {
		if !caller.offered(op) {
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

	operations := []agentSearchOperation{}

	for i, m := range matches {
		if i == operationSearchLimit {
			break
		}

		tool := "query"
		if m.op.Trigger {
			tool = "trigger"
		}

		operations = append(operations, agentSearchOperation{catalogOperation: caller.narrowed(m.op), Tool: tool})
	}

	return operations
}

func (s *service) searchKnowledge(result *agentSearchResult, req agentSearchRequest, searchType string) {
	if s.searchService == nil {
		result.Note = knowledgeUnavailable

		return
	}

	var err error

	switch searchType {
	case searchsvc.SearchTypeExamples:
		result.Examples, err = s.searchService.SearchExamples(req.Query, req.Category, req.Dataset, req.Limit)
	case searchsvc.SearchTypeRunbooks:
		result.Runbooks, err = s.searchService.SearchRunbooks(req.Query, req.Tag, req.Limit)
	case searchsvc.SearchTypeEIPs:
		result.EIPs, err = s.searchService.SearchEIPs(req.Query, req.Status, "", "", req.Limit)
	case searchsvc.SearchTypeConsensusSpecs:
		result.Specs, err = s.searchService.SearchSpecs(req.Query, req.Fork, req.Limit)
	default:
		var all *searchsvc.SearchAllResponse

		all, err = s.searchService.SearchAll(req.Query, req.Limit)
		if err == nil {
			result.Examples, result.Runbooks, result.EIPs, result.Specs = all.Examples, all.Runbooks, all.EIPs, all.Specs

			if all.Examples == nil && all.Runbooks == nil && all.EIPs == nil && all.Specs == nil {
				result.Note = knowledgeUnavailable
			}
		}
	}

	if err != nil {
		result.Note = err.Error()
	}
}

const agentInstructions = `panda gives you Ethereum data with the access of the person you work for.
Call search first: it returns operation ids with their arguments, plus example queries, runbooks, EIPs and consensus specs.
Run read operations with query and, when allowed, operations with side effects with trigger.
Before writing SQL, read the table schema with resources.read.`

const searchDescription = `Find operations and their arguments for a task, plus example queries, runbooks, EIPs and consensus specs.
Run the operations it returns with the tool it names (query or trigger). Long documents come back as refs; read one with the resources.read operation.
Set type to search one kind of knowledge and to use its filters: category and dataset for examples, tag for runbooks, status for eips, fork for consensus-specs.`

func (s *service) newAgentMCPServer(callerFrom agentCallerFunc, opts ...mcpserver.ServerOption) *mcpserver.MCPServer {
	srv := mcpserver.NewMCPServer("panda", version.Version, append([]mcpserver.ServerOption{
		mcpserver.WithToolCapabilities(false),
		mcpserver.WithInstructions(agentInstructions),
		mcpserver.WithToolFilter(func(ctx context.Context, tools []mcp.Tool) []mcp.Tool {
			if caller, ok := callerFrom(ctx); ok && caller.canTrigger() {
				return tools
			}

			return slices.DeleteFunc(tools, func(t mcp.Tool) bool { return t.Name == "trigger" })
		}),
	}, opts...)...)

	srv.AddTool(mcp.NewTool("search",
		mcp.WithTitleAnnotation("Search panda"),
		mcp.WithDescription(searchDescription),
		mcp.WithString("query", mcp.Required(), mcp.Description("What you need, e.g. 'blocks proposed per client', 'validator balance' or an error message")),
		mcp.WithString("type", mcp.Enum(
			searchsvc.SearchTypeExamples,
			searchsvc.SearchTypeRunbooks,
			searchsvc.SearchTypeNotebooks,
			searchsvc.SearchTypeEIPs,
			searchsvc.SearchTypeConsensusSpecs,
			searchsvc.SearchTypeSpecs,
		), mcp.Description("Optional. Search only one kind of knowledge: examples (query snippets), runbooks (investigation procedures), eips, or consensus-specs (spec documents and constants). notebooks and specs are aliases.")),
		mcp.WithString("category", mcp.Description("Optional, with type=examples: an example category, e.g. attestations")),
		mcp.WithString("dataset", mcp.Description("Optional, with type=examples: a dataset name")),
		mcp.WithString("tag", mcp.Description("Optional, with type=runbooks: a runbook tag, e.g. finality")),
		mcp.WithString("status", mcp.Description("Optional, with type=eips: an EIP status, e.g. Final or Draft")),
		mcp.WithString("fork", mcp.Description("Optional, with type=consensus-specs: a fork, e.g. deneb or electra")),
		mcp.WithInteger("limit", mcp.Min(1), mcp.Max(searchsvc.MaxExampleSearchLimit), mcp.Description("Optional. Knowledge results per kind; defaults to 3")),
		mcp.WithReadOnlyHintAnnotation(true), mcp.WithDestructiveHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false),
	), s.wrapToolHandler("search", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		caller, ok := callerFrom(ctx)
		if !ok {
			return mcp.NewToolResultError("not authenticated"), nil
		}

		caller.recordUse(ctx, false, false)

		result, err := s.agentSearch(caller, agentSearchRequest{
			Query:    req.GetString("query", ""),
			Type:     req.GetString("type", ""),
			Category: req.GetString("category", ""),
			Dataset:  req.GetString("dataset", ""),
			Tag:      req.GetString("tag", ""),
			Status:   req.GetString("status", ""),
			Fork:     req.GetString("fork", ""),
			Limit:    req.GetInt("limit", 0),
		})
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		data, _ := json.MarshalIndent(result, "", "  ")

		return mcp.NewToolResultText(string(data)), nil
	}))

	operationTool := func(name, title, description string, trigger bool) {
		srv.AddTool(mcp.NewTool(name,
			mcp.WithTitleAnnotation(title),
			mcp.WithDescription(description),
			mcp.WithString("operation", mcp.Required(), mcp.Description("Operation id from search")),
			mcp.WithObject("args", mcp.Description("The operation's arguments, as listed by search")),
			mcp.WithReadOnlyHintAnnotation(!trigger), mcp.WithDestructiveHintAnnotation(trigger), mcp.WithOpenWorldHintAnnotation(false),
		), s.wrapToolHandler(name, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			caller, ok := callerFrom(ctx)
			if !ok {
				return mcp.NewToolResultError("not authenticated"), nil
			}

			args, _ := req.GetArguments()["args"].(map[string]any)

			_, body, err := s.callOperation(ctx, caller, req.GetString("operation", ""), args, trigger)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}

			return mcp.NewToolResultText(body), nil
		}))
	}

	operationTool("query", "Run a read operation", "Run a read-only panda operation found with search.", false)
	operationTool("trigger", "Run an action", "Run a panda operation with side effects, such as starting a workflow, claiming from a faucet or preparing an upload.", true)

	return srv
}
