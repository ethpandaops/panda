package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeActions struct {
	mu         sync.Mutex
	dispatches []map[string]any
	dispatchTo []string
	runPath    string
	runListed  bool
}

func (f *fakeActions) handler(t *testing.T) http.Handler {
	t.Helper()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/dispatches"):
			var body map[string]any
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))

			f.dispatches = append(f.dispatches, body)
			f.dispatchTo = append(f.dispatchTo, r.URL.Path)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workflow_run_id": 7,
				"run_url":         "https://api.github.com/run/7",
				"html_url":        "https://github.com/run/7",
			})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs"):
			f.runListed = true
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workflow_runs": []map[string]any{{
					"id":         99,
					"status":     "queued",
					"html_url":   "https://github.com/run/99",
					"created_at": time.Now().UTC().Add(time.Minute).Format(time.RFC3339),
				}},
			})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/actions/runs/7"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 7, "status": "completed", "conclusion": "success",
				"html_url": "https://github.com/run/7", "path": f.runPath,
			})
		default:
			http.NotFound(w, r)
		}
	})
}

func mustSchema(t *testing.T, raw string) *jsonschema.Resolved {
	t.Helper()

	var schema jsonschema.Schema
	require.NoError(t, json.Unmarshal([]byte(raw), &schema))

	resolved, err := schema.Resolve(nil)
	require.NoError(t, err)

	return resolved
}

func testWorkflows(t *testing.T) []Workflow {
	t.Helper()

	pinned := "org/tool@main"

	return []Workflow{
		{
			ID:         "integration",
			Repository: "example-org/tests",
			File:       "integration.yaml",
			Ref:        "main",
			Inputs: map[string]WorkflowInput{
				"tool_version": {Value: &pinned},
				"mode":         {Enum: []string{"fast", "full"}},
				"fixtures_tag": {Pattern: regexp.MustCompile(`^(?:v[0-9]+\.[0-9]+)$`)},
				"clients":      {Required: true, Format: "json", Schema: mustSchema(t, `{"type":"array","items":{"enum":["alpha","beta"]}}`)},
				"client_config": {Format: "yaml", Schema: mustSchema(t, `{
					"type":"array",
					"items":{"type":"object","required":["client"],"additionalProperties":false,
						"properties":{"client":{"type":"string"},"nametag":{"type":"string"},
							"build_args":{"type":"object","additionalProperties":false,
								"properties":{"baseimage":{"type":"string"},"tag":{"type":"string"}}}}}}`)},
			},
		},
		{ID: "restricted", Repository: "example-org/tests", File: "restricted.yaml", Ref: "main"},
	}
}

func newTestWorkflowsHandler(t *testing.T, fake *fakeActions, allowed map[string]bool) *WorkflowsHandler {
	t.Helper()

	srv := httptest.NewServer(fake.handler(t))
	t.Cleanup(srv.Close)

	log := logrus.New()
	log.SetOutput(io.Discard)

	h := NewWorkflowsHandler(log, GitHubConfig{Token: "t"}, testWorkflows(t), nil,
		func(_ context.Context, action, id string, _ bool) bool { return allowed[action+":"+id] })
	h.github.apiBase = srv.URL

	return h
}

func serveWorkflows(h *WorkflowsHandler, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))

	return rec
}

func TestWorkflowDispatchValidatesInputs(t *testing.T) {
	t.Parallel()

	const clientConfig = "- client: alpha\n  nametag: v1.2.3\n  build_args:\n    baseimage: registry.example/alpha\n    tag: v1.2.3\n"

	for _, tt := range []struct {
		name       string
		inputs     map[string]string
		wantStatus int
		wantError  string
		wantSent   map[string]any
	}{
		{
			name:       "valid inputs, fixed value filled in",
			inputs:     map[string]string{"clients": `["alpha"]`, "mode": "fast", "fixtures_tag": "v1.2", "client_config": clientConfig},
			wantStatus: http.StatusOK,
			wantSent: map[string]any{
				"clients": `["alpha"]`, "mode": "fast", "fixtures_tag": "v1.2", "tool_version": "org/tool@main",
				"client_config": `[{"build_args":{"baseimage":"registry.example/alpha","tag":"v1.2.3"},"client":"alpha","nametag":"v1.2.3"}]`,
			},
		},
		{
			name:       "yaml merge keys are resolved before validation and dispatch",
			inputs:     map[string]string{"clients": "[ \"alpha\" ]", "client_config": "- &a {client: alpha}\n- <<: *a\n  nametag: x\n"},
			wantStatus: http.StatusOK,
			wantSent: map[string]any{
				"clients":       `["alpha"]`,
				"client_config": `[{"client":"alpha"},{"client":"alpha","nametag":"x"}]`,
				"tool_version":  "org/tool@main",
			},
		},
		{name: "undeclared input", inputs: map[string]string{"clients": `["alpha"]`, "extra_flags": "--x"}, wantStatus: http.StatusBadRequest, wantError: "extra_flags"},
		{name: "fixed value overridden", inputs: map[string]string{"clients": `["alpha"]`, "tool_version": "attacker/tool@main"}, wantStatus: http.StatusBadRequest, wantError: "fixed"},
		{name: "required input missing", inputs: map[string]string{"mode": "fast"}, wantStatus: http.StatusBadRequest, wantError: "required"},
		{name: "value outside enum", inputs: map[string]string{"clients": `["alpha"]`, "mode": "slow"}, wantStatus: http.StatusBadRequest, wantError: "one of"},
		{name: "pattern must match whole value", inputs: map[string]string{"clients": `["alpha"]`, "fixtures_tag": "v1.2; rm -rf /"}, wantStatus: http.StatusBadRequest, wantError: "must match"},
		{name: "json schema rejects unknown client", inputs: map[string]string{"clients": `["alpha","gamma"]`}, wantStatus: http.StatusBadRequest, wantError: "clients"},
		{name: "yaml schema rejects extra build arg", inputs: map[string]string{"clients": `["alpha"]`, "client_config": "- client: alpha\n  build_args:\n    dockerfile: evil\n"}, wantStatus: http.StatusBadRequest, wantError: "client_config"},
		{name: "invalid yaml", inputs: map[string]string{"clients": `["alpha"]`, "client_config": "- client: [unclosed"}, wantStatus: http.StatusBadRequest, wantError: "invalid YAML"},
		{name: "too long", inputs: map[string]string{"clients": `["alpha"]`, "mode": strings.Repeat("a", 5000)}, wantStatus: http.StatusBadRequest, wantError: "longer than"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := &fakeActions{}
			h := newTestWorkflowsHandler(t, fake, map[string]bool{"dispatch:integration": true})

			body, err := json.Marshal(WorkflowDispatchRequest{Workflow: "integration", Inputs: tt.inputs})
			require.NoError(t, err)

			rec := serveWorkflows(h, http.MethodPost, "/workflows/dispatch", string(body))
			require.Equal(t, tt.wantStatus, rec.Code, rec.Body.String())

			fake.mu.Lock()
			defer fake.mu.Unlock()

			if tt.wantStatus != http.StatusOK {
				assert.Contains(t, rec.Body.String(), tt.wantError)
				assert.Empty(t, fake.dispatches, "an invalid dispatch must not reach GitHub")

				return
			}

			require.Len(t, fake.dispatches, 1)
			assert.Equal(t, "/repos/example-org/tests/actions/workflows/integration.yaml/dispatches", fake.dispatchTo[0])
			assert.Equal(t, "main", fake.dispatches[0]["ref"])
			assert.Equal(t, true, fake.dispatches[0]["return_run_details"])
			assert.False(t, fake.runListed, "the run comes from the dispatch response, not a time-based guess")
			assert.Equal(t, tt.wantSent, fake.dispatches[0]["inputs"])
			assert.Contains(t, rec.Body.String(), `"run_id":7`)
		})
	}
}

func TestWorkflowsAreAuthorizedPerWorkflow(t *testing.T) {
	t.Parallel()

	fake := &fakeActions{runPath: ".github/workflows/integration.yaml"}
	h := newTestWorkflowsHandler(t, fake, map[string]bool{"dispatch:integration": true})

	for _, id := range []string{"restricted", "does-not-exist"} {
		rec := serveWorkflows(h, http.MethodPost, "/workflows/dispatch", `{"workflow":"`+id+`"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code, id)
	}

	rec := serveWorkflows(h, http.MethodGet, "/workflows", "")
	require.Equal(t, http.StatusOK, rec.Code)

	var list struct {
		Workflows []WorkflowSummary `json:"workflows"`
	}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&list))
	require.Len(t, list.Workflows, 1)
	assert.Equal(t, "integration", list.Workflows[0].ID)

	// Dispatch does not imply read.
	rec = serveWorkflows(h, http.MethodPost, "/workflows/run-status", `{"workflow":"integration","run_id":7}`)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	fake.mu.Lock()
	defer fake.mu.Unlock()
	assert.Empty(t, fake.dispatches)
}

func TestWorkflowRunStatusChecksRunBelongsToWorkflow(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		runPath    string
		wantStatus int
	}{
		{runPath: ".github/workflows/integration.yaml", wantStatus: http.StatusOK},
		{runPath: ".github/workflows/integration.yaml@refs/heads/main", wantStatus: http.StatusOK},
		{runPath: ".github/workflows/other.yaml", wantStatus: http.StatusNotFound},
	} {
		fake := &fakeActions{runPath: tt.runPath}
		h := newTestWorkflowsHandler(t, fake, map[string]bool{"read:integration": true})

		rec := serveWorkflows(h, http.MethodPost, "/workflows/run-status", `{"workflow":"integration","run_id":7}`)
		assert.Equal(t, tt.wantStatus, rec.Code, tt.runPath)
	}
}

func TestWorkflowCooldownAdmitsOneConcurrentDispatch(t *testing.T) {
	t.Parallel()

	fake := &fakeActions{}
	h := newTestWorkflowsHandler(t, fake, map[string]bool{"dispatch:restricted": true})

	const callers = 8

	codes := make(chan int, callers)

	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)

		go func() {
			defer wg.Done()
			codes <- serveWorkflows(h, http.MethodPost, "/workflows/dispatch", `{"workflow":"restricted"}`).Code
		}()
	}

	wg.Wait()
	close(codes)

	counts := map[int]int{}
	for code := range codes {
		counts[code]++
	}

	assert.Equal(t, map[int]int{http.StatusOK: 1, http.StatusTooManyRequests: callers - 1}, counts)
}

func TestWorkflowFailedDispatchReleasesCooldown(t *testing.T) {
	t.Parallel()

	h := newTestWorkflowsHandler(t, &fakeActions{}, map[string]bool{"dispatch:restricted": true})
	h.github.httpClient = &http.Client{Transport: errRoundTripper{}}

	for range 2 {
		rec := serveWorkflows(h, http.MethodPost, "/workflows/dispatch", `{"workflow":"restricted"}`)
		assert.Equal(t, http.StatusBadGateway, rec.Code, "a failed dispatch must not start the cooldown")
	}
}

func TestWorkflowRequestBodyIsCapped(t *testing.T) {
	t.Parallel()

	fake := &fakeActions{}
	h := newTestWorkflowsHandler(t, fake, map[string]bool{"dispatch:integration": true})

	body := `{"workflow":"integration","inputs":{"mode":"` + strings.Repeat("a", maxWorkflowRequestBytes) + `"}}`
	rec := serveWorkflows(h, http.MethodPost, "/workflows/dispatch", body)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestWorkflowDispatchDoesNotGuessRunWhenGitHubReturnsNone(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusNoContent)

			return
		}

		t.Errorf("unexpected run lookup %s %s", r.Method, r.URL.Path)
	}))
	t.Cleanup(srv.Close)

	log := logrus.New()
	log.SetOutput(io.Discard)

	h := NewWorkflowsHandler(log, GitHubConfig{Token: "t"}, testWorkflows(t), nil,
		func(context.Context, string, string, bool) bool { return true })
	h.github.apiBase = srv.URL

	rec := serveWorkflows(h, http.MethodPost, "/workflows/dispatch", `{"workflow":"restricted"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "run_id")
}

func TestWorkflowSelectorPicksTheFile(t *testing.T) {
	t.Parallel()

	fake := &fakeActions{runPath: ".github/workflows/build-push-geth.yml"}

	srv := httptest.NewServer(fake.handler(t))
	t.Cleanup(srv.Close)

	log := logrus.New()
	log.SetOutput(io.Discard)

	h := NewWorkflowsHandler(log, GitHubConfig{Token: "t"}, []Workflow{{
		ID:         "builds",
		Repository: "example-org/builder",
		File:       "build-push-{client}.yml",
		Selector:   "client",
		Ref:        "main",
		Inputs: map[string]WorkflowInput{
			"client": {Required: true, Pattern: regexp.MustCompile(`^(?:[a-z0-9][a-z0-9-]{0,62})$`)},
			"ref":    {Pattern: regexp.MustCompile(`^(?:[A-Za-z0-9._/-]{1,255})$`)},
		},
	}}, nil, func(context.Context, string, string, bool) bool { return true })
	h.github.apiBase = srv.URL

	for body, want := range map[string]int{
		`{"workflow":"builds","inputs":{"client":"geth","ref":"master"}}`: http.StatusOK,
		`{"workflow":"builds","inputs":{"client":"../deploy"}}`:           http.StatusBadRequest,
		`{"workflow":"builds","inputs":{"ref":"master"}}`:                 http.StatusBadRequest,
	} {
		rec := serveWorkflows(h, http.MethodPost, "/workflows/dispatch", body)
		assert.Equal(t, want, rec.Code, body)
	}

	fake.mu.Lock()
	require.Len(t, fake.dispatches, 1)
	assert.Equal(t, "/repos/example-org/builder/actions/workflows/build-push-geth.yml/dispatches", fake.dispatchTo[0])
	assert.Equal(t, map[string]any{"ref": "master"}, fake.dispatches[0]["inputs"], "the selector is not passed to the workflow")
	fake.mu.Unlock()

	for runPath, want := range map[string]int{
		".github/workflows/build-push-geth.yml": http.StatusOK,
		".github/workflows/deploy.yml":          http.StatusNotFound,
		".github/workflows/build-push-.yml":     http.StatusNotFound,
	} {
		fake.mu.Lock()
		fake.runPath = runPath
		fake.mu.Unlock()

		rec := serveWorkflows(h, http.MethodPost, "/workflows/run-status", `{"workflow":"builds","run_id":7}`)
		assert.Equal(t, want, rec.Code, runPath)
	}
}

func TestGitHubActionsServeTheWorkflowTheyDescribe(t *testing.T) {
	t.Parallel()

	fake := &fakeActions{}

	srv := httptest.NewServer(fake.handler(t))
	t.Cleanup(srv.Close)

	log := logrus.New()
	log.SetOutput(io.Discard)

	h := NewWorkflowsHandler(log, GitHubConfig{Token: "t"}, []Workflow{
		{
			ID:         "builds",
			Repository: "example-org/builder",
			File:       "build-push-{client}.yml",
			Selector:   "client",
			Ref:        "master",
			Inputs: map[string]WorkflowInput{
				"client": {Required: true, Pattern: regexp.MustCompile(`^(?:[a-z0-9][a-z0-9-]{0,62})$`)},
				"ref":    {Pattern: regexp.MustCompile(`^(?:[A-Za-z0-9._/-]{1,255})$`)},
			},
		},
		{ID: "deploy", Repository: "example-org/builder", File: "deploy.yml", Ref: "master"},
	}, nil, func(_ context.Context, action, id string, _ bool) bool { return id == "builds" })
	h.github.apiBase = srv.URL

	serve := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeGitHubActions(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))

		return rec
	}

	for body, want := range map[string]int{
		`{"repository":"example-org/builder","workflow":"build-push-geth.yml","ref":"master","inputs":{"ref":"v1.2"}}`: http.StatusOK,
		`{"repository":"example-org/builder","workflow":"build-push-lodestar.yml","inputs":{"ref":"unstable"}}`:        http.StatusOK,
		`{"repository":"example-org/builder","workflow":"build-push-geth.yml","ref":"master","inputs":{"ref":"a b"}}`:  http.StatusBadRequest,
		`{"repository":"example-org/builder","workflow":"build-push-geth.yml","inputs":{"extra_flags":"x"}}`:           http.StatusBadRequest,
		`{"repository":"example-org/builder","workflow":"build-push-geth.yml","inputs":{"client":"reth"}}`:             http.StatusForbidden,
		`{"repository":"example-org/builder","workflow":"build-push-geth.yml","ref":"evil","inputs":{}}`:               http.StatusForbidden,
		`{"repository":"example-org/builder","workflow":"build-push-../x.yml","inputs":{}}`:                            http.StatusForbidden,
		`{"repository":"example-org/builder","workflow":"deploy.yml","inputs":{}}`:                                     http.StatusForbidden,
		`{"repository":"example-org/other","workflow":"build-push-geth.yml","inputs":{}}`:                              http.StatusForbidden,
	} {
		rec := serve("/github/actions/trigger", body)
		assert.Equal(t, want, rec.Code, "%s: %s", body, rec.Body.String())
	}

	fake.mu.Lock()
	require.Len(t, fake.dispatches, 2)
	assert.ElementsMatch(t, []string{
		"/repos/example-org/builder/actions/workflows/build-push-geth.yml/dispatches",
		"/repos/example-org/builder/actions/workflows/build-push-lodestar.yml/dispatches",
	}, fake.dispatchTo)
	for _, dispatch := range fake.dispatches {
		assert.Equal(t, "master", dispatch["ref"])
		assert.NotContains(t, dispatch["inputs"], "client")
	}
	fake.mu.Unlock()

	for runPath, want := range map[string]int{
		".github/workflows/build-push-geth.yml": http.StatusOK,
		".github/workflows/deploy.yml":          http.StatusNotFound,
	} {
		fake.mu.Lock()
		fake.runPath = runPath
		fake.mu.Unlock()

		rec := serve("/github/actions/run-status", `{"repository":"example-org/builder","run_id":7}`)
		assert.Equal(t, want, rec.Code, runPath)
	}

	assert.Equal(t, http.StatusForbidden, serve("/github/actions/run-status", `{"repository":"example-org/other","run_id":7}`).Code)
}
