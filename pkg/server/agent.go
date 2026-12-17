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
	"unicode"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/ethpandaops/panda/internal/version"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/resource"
	"github.com/ethpandaops/panda/pkg/searchsvc"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

const (
	agentResultLimit      = 60_000
	operationSearchLimit  = 25
	operationKeywordBoost = 0.15
)

func runDatasourceList(s *service, r *http.Request, _ map[string]any) (*httptest.ResponseRecorder, error) {
	rec := httptest.NewRecorder()
	s.handleAPIDatasources(rec, r)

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
	rec := httptest.NewRecorder()

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "/?uri="+url.QueryEscape(uri), nil)
	if err != nil {
		return nil, err
	}

	s.handleAPIReadResource(rec, req)

	return rec, nil
}

func (a *authority) narrowed(op catalogOperation) catalogOperation {
	if a.kind != principalConnection {
		return op
	}

	p := a.grant
	op.Args = slices.Clone(op.Args)

	for i, arg := range op.Args {
		switch {
		case arg.Name == "datasource" && op.def.Needs.Kind == operations.RequiresDatasource && !p.AllData:
			op.Args[i].Enum = p.DatasourcesOfType(op.def.Needs.Name)
		case arg.Name == "workflow" && op.def.Needs.Kind == operations.RequiresWorkflow:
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

func (a *authority) recordUse(ctx context.Context, operation string, failed, denied bool) {
	if a.record != nil {
		a.record(ctx, operation, failed, denied)
	}
}

func (a *authority) recordCall(ctx context.Context, operation string, status int) {
	a.recordUse(ctx, operation, status >= 400 && status != http.StatusForbidden, status == http.StatusForbidden)
}

const unknownOperation = "unknown"

func recordedOperation(id string) string {
	if _, found := catalogOperationByID(id); found {
		return id
	}

	return unknownOperation
}

func (s *service) callOperation(ctx context.Context, id string, args map[string]any, trigger bool) (operations.Media, error) {
	op, found := catalogOperationByID(id)

	switch {
	case !found:
		return operations.Media{}, operations.NewError(http.StatusNotFound, fmt.Sprintf("unknown operation %q; use search to find operations", id))
	case op.trigger() != trigger && trigger:
		return operations.Media{}, operations.NewError(http.StatusBadRequest, id+" has no side effects; use the query tool")
	case op.trigger() != trigger:
		return operations.Media{}, operations.NewError(http.StatusBadRequest, id+" has side effects; use the trigger tool")
	}

	if args == nil {
		args = map[string]any{}
	}

	body, err := json.Marshal(operations.Request{Args: args})
	if err != nil {
		return operations.Media{}, operations.NewError(http.StatusBadRequest, err.Error())
	}

	media, err := s.execute(ctx, id, body)

	var failed *operations.Error
	if err != nil && !errors.As(err, &failed) {
		return operations.Media{}, operations.NewError(http.StatusBadGateway, err.Error())
	}

	return media, err
}

func resultStatus(media operations.Media, err error) int {
	var failed *operations.Error

	switch {
	case errors.As(err, &failed):
		return failed.Status
	case err != nil:
		return http.StatusInternalServerError
	case media.Status == 0:
		return http.StatusOK
	default:
		return media.Status
	}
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

func (s *service) agentSearch(caller *authority, req agentSearchRequest) (agentSearchResult, error) {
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

	if named := namedOperations(caller, req.Query); len(named) > 0 {
		return agentSearchResult{Operations: named}, nil
	}

	result := agentSearchResult{Operations: s.searchOperations(caller, req.Query)}

	if req.Query != "" {
		s.searchKnowledge(&result, req, searchType)
	}

	return result, nil
}

func (s *service) handleAPISearchOperations(w http.ResponseWriter, r *http.Request) {
	caller, ok := authorityFrom(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, errNoAuthority.Error())

		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("query"))

	found := namedOperations(caller, query)
	if len(found) == 0 {
		found = s.searchOperations(caller, query)
	}

	response := serverapi.SearchOperationsResponse{Query: query, Operations: make([]serverapi.SearchOperation, 0, len(found))}
	for _, op := range found {
		response.Operations = append(response.Operations, serverapi.SearchOperation{ID: op.ID, Summary: op.Summary, Args: op.Args, Tool: op.Tool})
	}

	writeJSON(w, http.StatusOK, response)
}

type operationSimilarity interface {
	Similarity(query string) (map[string]float64, error)
}

func operationDocs() []resource.OperationDoc {
	docs := make([]resource.OperationDoc, 0, len(operationCatalog))

	for _, op := range operationCatalog {
		names := make([]string, 0, len(op.Args))
		for _, a := range op.Args {
			names = append(names, a.Name)
		}

		text := strings.NewReplacer(".", " ", "_", " ").Replace(op.ID) + ": " + op.Summary
		if len(names) > 0 {
			text += " Arguments: " + strings.Join(names, ", ") + "."
		}

		docs = append(docs, resource.OperationDoc{ID: op.ID, Text: text})
	}

	return docs
}

func namedOperations(caller *authority, query string) []agentSearchOperation {
	var named []agentSearchOperation

	for _, id := range strings.FieldsFunc(query, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		if op, ok := catalogOperationByID(id); ok && caller.offers(op.def) {
			named = append(named, agentSearchOperation{catalogOperation: caller.narrowed(op), Tool: op.tool()})
		}
	}

	return named
}

func (op catalogOperation) tool() string {
	if op.trigger() {
		return "trigger"
	}

	return "query"
}

func (s *service) searchOperations(caller *authority, query string) []agentSearchOperation {
	words := strings.Fields(strings.ToLower(query))

	var similarity map[string]float64

	if s.operationIndex != nil && len(words) > 0 {
		if scores, err := s.operationIndex.Similarity(query); err == nil {
			similarity = scores
		}
	}

	type scored struct {
		op    catalogOperation
		score float64
	}

	var matches []scored

	for _, op := range operationCatalog {
		if !caller.offers(op.def) {
			continue
		}

		text := strings.ToLower(op.ID + " " + op.Summary)
		hits := 0

		for _, w := range words {
			if strings.Contains(text, w) {
				hits++
			}
		}

		switch {
		case similarity != nil:
			matches = append(matches, scored{op, similarity[op.ID] + operationKeywordBoost*float64(hits)/float64(len(words))})
		case hits > 0 || len(words) == 0:
			matches = append(matches, scored{op, float64(hits)})
		}
	}

	sort.SliceStable(matches, func(i, j int) bool { return matches[i].score > matches[j].score })

	operations := []agentSearchOperation{}

	for i, m := range matches {
		if i == operationSearchLimit && len(words) > 0 {
			break
		}

		summary := m.op
		summary.Args = nil
		operations = append(operations, agentSearchOperation{catalogOperation: summary, Tool: m.op.tool()})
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
Call search first: it returns operation ids with summaries, plus example queries, runbooks, EIPs and consensus specs.
Search an operation id to get its arguments before you run it. Search with an empty query lists every operation you can use.
Run read operations with query and, when allowed, operations with side effects with trigger.
Before writing SQL, read the table schema with resources.read.
How to use panda well: skill://panda/SKILL.md`

const searchDescription = `Find operations for a task, plus example queries, runbooks, EIPs and consensus specs. Operations come back as id and summary.
Set query to one or more operation ids, separated by spaces, to get their full arguments; run them with the tool each names (query or trigger). Leave query empty to list every operation you can use. Long documents come back as refs; read one with the resources.read operation.
Set type to search one kind of knowledge and to use its filters: category and dataset for examples, tag for runbooks, status for eips, fork for consensus-specs.`

func (s *service) newAgentMCPServer(opts ...mcpserver.ServerOption) *mcpserver.MCPServer {
	srv := mcpserver.NewMCPServer("panda", version.Version, append([]mcpserver.ServerOption{
		mcpserver.WithToolCapabilities(false),
		mcpserver.WithResourceCapabilities(false, false),
		mcpserver.WithExtensions(map[string]any{skillsExtension: map[string]any{}}),
		mcpserver.WithInstructions(agentInstructions),
		mcpserver.WithToolFilter(func(ctx context.Context, tools []mcp.Tool) []mcp.Tool {
			if caller, ok := authorityFrom(ctx); ok && caller.canTrigger() {
				return tools
			}

			return slices.DeleteFunc(tools, func(t mcp.Tool) bool { return t.Name == "trigger" })
		}),
	}, opts...)...)

	srv.AddTool(mcp.NewTool("search",
		mcp.WithTitleAnnotation("Search panda"),
		mcp.WithDescription(searchDescription),
		mcp.WithString("query", mcp.Description("What you need, e.g. 'blocks proposed per client', 'validator balance' or an error message; operation ids for their arguments; empty to list every operation you can use")),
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
		caller, ok := authorityFrom(ctx)
		if !ok {
			return mcp.NewToolResultError("not authenticated"), nil
		}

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
		caller.recordUse(ctx, "search", err != nil, false)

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
			mcp.WithObject("args", mcp.Description("The operation's arguments; search its id to list them")),
			mcp.WithReadOnlyHintAnnotation(!trigger), mcp.WithDestructiveHintAnnotation(trigger), mcp.WithOpenWorldHintAnnotation(false),
		), s.wrapToolHandler(name, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			caller, ok := authorityFrom(ctx)
			if !ok {
				return mcp.NewToolResultError("not authenticated"), nil
			}

			args, err := operationToolArgs(req)
			if err != nil {
				caller.recordUse(ctx, recordedOperation(req.GetString("operation", "")), true, false)

				return mcp.NewToolResultError(err.Error()), nil
			}

			id := req.GetString("operation", "")
			media, err := s.callOperation(ctx, id, args, trigger)

			result, status := agentResult(id, trigger, media, err)
			caller.recordCall(ctx, recordedOperation(id), status)

			return result, nil
		}))
	}

	operationTool("query", "Run a read operation", "Run a read-only panda operation found with search.", false)
	operationTool("trigger", "Run an action", "Run a panda operation with side effects, such as starting a workflow, claiming from a faucet or preparing an upload.", true)

	addSkillResources(srv, agentSkills)

	return srv
}

func operationToolArgs(req mcp.CallToolRequest) (map[string]any, error) {
	var call struct {
		Args json.RawMessage `json:"args"`
	}

	if err := req.BindArguments(&call); err != nil || len(call.Args) == 0 {
		return nil, err
	}

	var args map[string]any
	if err := decodeJSONNumbers(bytes.NewReader(call.Args), &args); err != nil {
		return nil, errors.New("args must be an object")
	}

	return args, nil
}
