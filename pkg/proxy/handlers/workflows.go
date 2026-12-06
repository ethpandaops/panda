package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/sirupsen/logrus"
	"gopkg.in/yaml.v3"
)

// Workflow actions passed to a WorkflowAuthorizer.
const (
	WorkflowActionDispatch = "dispatch"
	WorkflowActionRead     = "read"
)

const (
	// defaultWorkflowInputMaxLength caps an input value when the input sets no
	// max_length.
	defaultWorkflowInputMaxLength = 4096

	maxWorkflowRequestBytes = 256 << 10
)

// WorkflowAuthorizer reports whether the caller in ctx may perform action on
// the workflow with the given ID. When audit is true the decision is recorded
// as the request's authorization outcome.
type WorkflowAuthorizer func(ctx context.Context, action, workflowID string, audit bool) bool

// Workflow is one dispatchable workflow: a fixed repository, workflow file
// and ref, and the only inputs a caller may pass.
type Workflow struct {
	ID          string
	Description string
	Repository  string
	// File is the workflow file name. When Selector is set it contains
	// "{<Selector>}", replaced by that input's value, and the input selects
	// the file instead of being passed to the workflow.
	File     string
	Selector string
	Ref      string
	Inputs   map[string]WorkflowInput
}

var workflowFileName = regexp.MustCompile(`^[A-Za-z0-9_.-]+\.ya?ml$`)

// WorkflowInput constrains one workflow_dispatch input. Exactly one of Value,
// Enum, Pattern or Schema is set.
type WorkflowInput struct {
	Description string
	Required    bool
	MaxLength   int
	// Value is sent on every dispatch; a caller may omit it or pass the same.
	Value *string
	Enum  []string
	// Pattern must match the whole value.
	Pattern *regexp.Regexp
	// Schema validates the value after parsing it as Format ("json" or "yaml").
	Schema *jsonschema.Resolved
	Format string
}

// WorkflowSummary describes a workflow to callers that may dispatch it.
type WorkflowSummary struct {
	ID          string                 `json:"id"`
	Description string                 `json:"description,omitempty"`
	Repository  string                 `json:"repository"`
	Workflow    string                 `json:"workflow"`
	Ref         string                 `json:"ref"`
	Inputs      []WorkflowInputSummary `json:"inputs,omitempty"`
}

// WorkflowInputSummary describes one input a caller may pass.
type WorkflowInputSummary struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Value       *string  `json:"value,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
	Format      string   `json:"format,omitempty"`
	MaxLength   int      `json:"max_length"`
}

// WorkflowDispatchRequest is the body of POST /workflows/dispatch.
type WorkflowDispatchRequest struct {
	Workflow string            `json:"workflow"`
	Inputs   map[string]string `json:"inputs,omitempty"`
}

// WorkflowRunStatusRequest is the body of POST /workflows/run-status.
type WorkflowRunStatusRequest struct {
	Workflow string `json:"workflow"`
	RunID    int64  `json:"run_id"`
}

// WorkflowsHandler serves /workflows: listing, dispatching and checking runs
// of the configured workflows, each authorized per workflow.
type WorkflowsHandler struct {
	log       logrus.FieldLogger
	workflows []Workflow
	byID      map[string]Workflow
	github    *GitHubHandler
	authorize WorkflowAuthorizer
}

// NewWorkflowsHandler creates a handler for workflows. The GitHub credentials
// in cfg are limited to the workflows' repositories.
func NewWorkflowsHandler(
	log logrus.FieldLogger,
	cfg GitHubConfig,
	workflows []Workflow,
	globalLimiter GlobalTriggerRateLimiter,
	authorize WorkflowAuthorizer,
) *WorkflowsHandler {
	log = log.WithField("handler", "workflows")

	repositories := make([]string, 0, len(workflows))
	byID := make(map[string]Workflow, len(workflows))

	for _, workflow := range workflows {
		repositories = append(repositories, workflow.Repository)
		byID[workflow.ID] = workflow
	}

	return &WorkflowsHandler{
		log:       log,
		workflows: workflows,
		byID:      byID,
		github:    newGitHubHandler(log, cfg, repositories, globalLimiter),
		authorize: authorize,
	}
}

// ServeHTTP routes /workflows requests.
func (h *WorkflowsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkflowRequestBytes)

	switch route := strings.TrimPrefix(r.URL.Path, "/workflows"); {
	case (route == "" || route == "/") && r.Method == http.MethodGet:
		h.handleList(w, r)
	case route == "/dispatch" && r.Method == http.MethodPost:
		h.handleDispatch(w, r)
	case route == "/run-status" && r.Method == http.MethodPost:
		h.handleRunStatus(w, r)
	default:
		writeError(w, http.StatusNotFound, "unknown workflows endpoint: %s %s", r.Method, route)
	}
}

func (h *WorkflowsHandler) handleList(w http.ResponseWriter, r *http.Request) {
	summaries := make([]WorkflowSummary, 0, len(h.workflows))

	for _, workflow := range h.workflows {
		if h.authorize(r.Context(), WorkflowActionDispatch, workflow.ID, false) {
			summaries = append(summaries, workflow.summary())
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"workflows": summaries})
}

func (h *WorkflowsHandler) handleDispatch(w http.ResponseWriter, r *http.Request) {
	var req WorkflowDispatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: %v", err)
		return
	}

	workflow, ok := h.permitted(r.Context(), WorkflowActionDispatch, req.Workflow)
	if !ok {
		writeError(w, http.StatusForbidden, "workflow %q is not available to you", req.Workflow)
		return
	}

	h.dispatch(w, r, workflow, req.Inputs)
}

func (h *WorkflowsHandler) dispatch(w http.ResponseWriter, r *http.Request, workflow Workflow, requested map[string]string) {
	inputs, err := workflow.validateInputs(requested)
	if err != nil {
		writeError(w, http.StatusBadRequest, "%s", err.Error())
		return
	}

	file, inputs, err := workflow.resolveFile(inputs)
	if err != nil {
		writeError(w, http.StatusBadRequest, "%s", err.Error())
		return
	}

	resp, status, err := h.github.trigger(r.Context(), GitHubTriggerRequest{
		Repository: workflow.Repository,
		Workflow:   file,
		Ref:        workflow.Ref,
		Inputs:     inputs,
	})
	if err != nil {
		writeError(w, status, "%s", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

func (h *WorkflowsHandler) handleRunStatus(w http.ResponseWriter, r *http.Request) {
	var req WorkflowRunStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: %v", err)
		return
	}

	if req.RunID <= 0 {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}

	workflow, ok := h.permitted(r.Context(), WorkflowActionRead, req.Workflow)
	if !ok {
		writeError(w, http.StatusForbidden, "workflow %q is not available to you", req.Workflow)
		return
	}

	run, err := h.github.getRun(r.Context(), workflow.Repository, req.RunID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "failed to get run status: %v", err)
		return
	}

	if !workflow.isRunFile(runFile(run)) {
		writeError(w, http.StatusNotFound, "run %d is not a run of workflow %q", req.RunID, workflow.ID)
		return
	}

	writeRunStatus(w, run)
}

// ServeGitHubActions serves the /github actions API for callers without the
// github feature, as the configured workflows it describes: a trigger is a
// dispatch of the workflow with the same repository, ref and file, and a run
// status is a read of the workflow that run belongs to. Both are authorized
// and validated exactly as /workflows requests are.
func (h *WorkflowsHandler) ServeGitHubActions(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkflowRequestBytes)

	switch route := strings.TrimPrefix(r.URL.Path, "/github"); {
	case route == "/actions/trigger" && r.Method == http.MethodPost:
		h.handleGitHubTrigger(w, r)
	case route == "/actions/run-status" && r.Method == http.MethodPost:
		h.handleGitHubRunStatus(w, r)
	default:
		writeError(w, http.StatusForbidden, "forbidden: insufficient org membership for this datasource")
	}
}

func (h *WorkflowsHandler) handleGitHubTrigger(w http.ResponseWriter, r *http.Request) {
	var req GitHubTriggerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: %v", err)
		return
	}

	for _, candidate := range h.workflows {
		inputs, ok := candidate.triggeredBy(req)
		if !ok {
			continue
		}

		if workflow, ok := h.permitted(r.Context(), WorkflowActionDispatch, candidate.ID); ok {
			h.dispatch(w, r, workflow, inputs)
			return
		}
	}

	writeError(w, http.StatusForbidden, "workflow %q in %s is not available to you", req.Workflow, req.Repository)
}

func (h *WorkflowsHandler) handleGitHubRunStatus(w http.ResponseWriter, r *http.Request) {
	var req GitHubRunStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: %v", err)
		return
	}

	if req.RunID <= 0 {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}

	var readable []Workflow

	for _, workflow := range h.workflows {
		if workflow.Repository == req.Repository && h.authorize(r.Context(), WorkflowActionRead, workflow.ID, false) {
			readable = append(readable, workflow)
		}
	}

	if len(readable) == 0 {
		writeError(w, http.StatusForbidden, "runs in %s are not available to you", req.Repository)
		return
	}

	run, err := h.github.getRun(r.Context(), req.Repository, req.RunID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "failed to get run status: %v", err)
		return
	}

	for _, workflow := range readable {
		if workflow.isRunFile(runFile(run)) {
			h.authorize(r.Context(), WorkflowActionRead, workflow.ID, true)
			writeRunStatus(w, run)

			return
		}
	}

	writeError(w, http.StatusNotFound, "run %d is not a run of a workflow available to you", req.RunID)
}

func runFile(run *gitHubWorkflowRun) string {
	return path.Base(strings.SplitN(run.Path, "@", 2)[0])
}

func writeRunStatus(w http.ResponseWriter, run *gitHubWorkflowRun) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(GitHubRunStatusResponse{
		RunID:      run.ID,
		Status:     run.Status,
		Conclusion: run.Conclusion,
		HTMLURL:    run.HTMLURL,
	})
}

// permitted returns the workflow when it exists and the caller may perform
// action on it. Unknown and forbidden workflows are indistinguishable.
func (h *WorkflowsHandler) permitted(ctx context.Context, action, id string) (Workflow, bool) {
	workflow, ok := h.byID[id]
	if !ok || !h.authorize(ctx, action, id, true) {
		return Workflow{}, false
	}

	return workflow, true
}

func (w Workflow) summary() WorkflowSummary {
	summary := WorkflowSummary{
		ID:          w.ID,
		Description: w.Description,
		Repository:  w.Repository,
		Workflow:    w.File,
		Ref:         w.Ref,
	}

	for _, name := range sortedInputNames(w.Inputs) {
		input := w.Inputs[name]
		inputSummary := WorkflowInputSummary{
			Name:        name,
			Description: input.Description,
			Required:    input.Required,
			Value:       input.Value,
			Enum:        input.Enum,
			Format:      input.Format,
			MaxLength:   input.maxLength(),
		}

		if input.Pattern != nil {
			inputSummary.Pattern = input.Pattern.String()
		}

		summary.Inputs = append(summary.Inputs, inputSummary)
	}

	return summary
}

// resolveFile returns the workflow file to dispatch and the inputs to pass
// to it. With a Selector, the selector input picks the file and is removed
// from the inputs.
func (w Workflow) resolveFile(inputs map[string]string) (string, map[string]string, error) {
	if w.Selector == "" {
		return w.File, inputs, nil
	}

	value, ok := inputs[w.Selector]
	if !ok {
		return "", nil, fmt.Errorf("input %q is required", w.Selector)
	}

	file := strings.Replace(w.File, "{"+w.Selector+"}", value, 1)
	if !workflowFileName.MatchString(file) {
		return "", nil, fmt.Errorf("input %q does not name a workflow file", w.Selector)
	}

	forwarded := make(map[string]string, len(inputs)-1)
	for name, v := range inputs {
		if name != w.Selector {
			forwarded[name] = v
		}
	}

	return file, forwarded, nil
}

// triggeredBy defaults the ref to master, as GitHubHandler does.
func (w Workflow) triggeredBy(req GitHubTriggerRequest) (map[string]string, bool) {
	ref := req.Ref
	if ref == "" {
		ref = "master"
	}

	if req.Repository != w.Repository || ref != w.Ref || !w.isRunFile(req.Workflow) {
		return nil, false
	}

	inputs := make(map[string]string, len(req.Inputs)+1)
	for name, value := range req.Inputs {
		inputs[name] = value
	}

	if w.Selector != "" {
		if _, ok := inputs[w.Selector]; ok {
			return nil, false
		}

		prefix, suffix, _ := strings.Cut(w.File, "{"+w.Selector+"}")
		inputs[w.Selector] = req.Workflow[len(prefix) : len(req.Workflow)-len(suffix)]
	}

	return inputs, true
}

// isRunFile reports whether file is one this workflow can dispatch.
func (w Workflow) isRunFile(file string) bool {
	if w.Selector == "" {
		return file == w.File
	}

	prefix, suffix, _ := strings.Cut(w.File, "{"+w.Selector+"}")
	if !strings.HasPrefix(file, prefix) || !strings.HasSuffix(file, suffix) || len(file) <= len(prefix)+len(suffix) {
		return false
	}

	_, err := w.Inputs[w.Selector].validate(file[len(prefix) : len(file)-len(suffix)])

	return err == nil
}

// validateInputs checks caller inputs against the workflow's declared inputs
// and returns the inputs to dispatch, with fixed values filled in.
func (w Workflow) validateInputs(in map[string]string) (map[string]string, error) {
	for name := range in {
		if _, ok := w.Inputs[name]; !ok {
			return nil, fmt.Errorf("input %q is not allowed for workflow %q", name, w.ID)
		}
	}

	out := make(map[string]string, len(w.Inputs))

	for _, name := range sortedInputNames(w.Inputs) {
		input := w.Inputs[name]
		value, present := in[name]

		if input.Value != nil {
			if present && value != *input.Value {
				return nil, fmt.Errorf("input %q is fixed to %q", name, *input.Value)
			}

			out[name] = *input.Value

			continue
		}

		if !present {
			if input.Required {
				return nil, fmt.Errorf("input %q is required", name)
			}

			continue
		}

		canonical, err := input.validate(value)
		if err != nil {
			return nil, fmt.Errorf("input %q: %w", name, err)
		}

		out[name] = canonical
	}

	return out, nil
}

func (i WorkflowInput) maxLength() int {
	if i.MaxLength > 0 {
		return i.MaxLength
	}

	return defaultWorkflowInputMaxLength
}

// validate checks value and returns what to dispatch: the value itself, or
// for a schema-checked input the parsed value re-encoded as compact JSON, so
// the workflow receives exactly what was validated. JSON is valid YAML.
func (i WorkflowInput) validate(value string) (string, error) {
	if len(value) > i.maxLength() {
		return "", fmt.Errorf("longer than %d bytes", i.maxLength())
	}

	switch {
	case len(i.Enum) > 0:
		if !slices.Contains(i.Enum, value) {
			return "", fmt.Errorf("must be one of %s", strings.Join(i.Enum, ", "))
		}
	case i.Pattern != nil:
		if !i.Pattern.MatchString(value) {
			return "", fmt.Errorf("must match %s", i.Pattern.String())
		}
	case i.Schema != nil:
		instance, err := parseStructuredInput(i.Format, value)
		if err != nil {
			return "", err
		}

		if err := i.Schema.Validate(instance); err != nil {
			return "", err
		}

		canonical, err := json.Marshal(instance)
		if err != nil {
			return "", err
		}

		return string(canonical), nil
	}

	return value, nil
}

// parseStructuredInput parses a JSON or YAML value into the JSON data model
// the schema validator expects.
func parseStructuredInput(format, value string) (any, error) {
	var parsed any

	switch format {
	case "yaml":
		if err := yaml.Unmarshal([]byte(value), &parsed); err != nil {
			return nil, fmt.Errorf("invalid YAML: %w", err)
		}

		normalized, err := json.Marshal(parsed)
		if err != nil {
			return nil, fmt.Errorf("invalid YAML: %w", err)
		}

		parsed = nil
		if err := json.Unmarshal(normalized, &parsed); err != nil {
			return nil, fmt.Errorf("invalid YAML: %w", err)
		}
	default:
		if err := json.Unmarshal([]byte(value), &parsed); err != nil {
			return nil, fmt.Errorf("invalid JSON: %w", err)
		}
	}

	return parsed, nil
}

func sortedInputNames(inputs map[string]WorkflowInput) []string {
	names := make([]string, 0, len(inputs))
	for name := range inputs {
		names = append(names, name)
	}

	sort.Strings(names)

	return names
}
