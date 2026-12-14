package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
)

const (
	githubAPIBase = "https://api.github.com"

	// defaultAllowedRepository is the only repository allowed by default.
	defaultAllowedRepository = "ethpandaops/eth-client-docker-image-builder"

	// runFindTimeout is how long to poll for the triggered run after dispatch.
	runFindTimeout = 20 * time.Second
	// runFindInterval is how often to poll.
	runFindInterval = 2 * time.Second

	// workflowCooldown is the minimum time between triggers for the same workflow.
	workflowCooldown = 2 * time.Minute

	// globalTriggerKey is the single bucket key used for the cross-workflow
	// trigger budget enforced by the injected rate limiter.
	globalTriggerKey = "github-trigger"
)

// GlobalTriggerRateLimiter enforces the cross-workflow trigger budget. It is
// satisfied by the proxy's generic rate limiter; Allow consumes one unit from
// the bucket identified by key and reports whether the trigger may proceed.
type GlobalTriggerRateLimiter interface {
	Allow(key string) bool
}

// GitHubConfig holds GitHub API proxy configuration. Token, when set, is
// sent as-is on every request. Otherwise App is used to mint installation
// access tokens limited to defaultAllowedRepository with actions:write.
type GitHubConfig struct {
	Token string
	App   *GitHubAppConfig
}

// GitHubTriggerRequest is the request body for triggering a workflow.
type GitHubTriggerRequest struct {
	// Repository is the target GitHub repository (e.g. "ethpandaops/eth-client-docker-image-builder").
	Repository string `json:"repository"`
	// Workflow is the workflow filename (e.g. "build-push-geth.yml").
	Workflow string `json:"workflow"`
	// Ref is the git ref to run the workflow on (typically "master").
	Ref string `json:"ref"`
	// Inputs are the workflow_dispatch inputs.
	Inputs map[string]string `json:"inputs,omitempty"`
}

// GitHubTriggerResponse is the response from a successful workflow trigger.
type GitHubTriggerResponse struct {
	WorkflowURL string `json:"workflow_url"`
	RunID       int64  `json:"run_id,omitempty"`
	RunURL      string `json:"run_url,omitempty"`
}

// GitHubRunStatusRequest is the request for checking a run's status.
type GitHubRunStatusRequest struct {
	Repository string `json:"repository"`
	RunID      int64  `json:"run_id"`
}

// GitHubRunStatusResponse is the response from a run status check.
type GitHubRunStatusResponse struct {
	RunID      int64  `json:"run_id"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HTMLURL    string `json:"html_url"`
}

// gitHubWorkflowRun is a subset of the GitHub Actions run object.
type gitHubWorkflowRun struct {
	ID         int64  `json:"id"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HTMLURL    string `json:"html_url"`
	CreatedAt  string `json:"created_at"`
	Path       string `json:"path"`
}

// GitHubHandler handles GitHub API requests.
type GitHubHandler struct {
	log           logrus.FieldLogger
	apiBase       string
	token         string
	appTokens     *githubAppTokenSource
	httpClient    *http.Client
	globalLimiter GlobalTriggerRateLimiter
	repositories  map[string]struct{}
	// guessRunByTime keeps the pre-run-details behaviour of matching the run
	// by creation time when GitHub returns no run.
	guessRunByTime bool

	mu          sync.Mutex
	lastTrigger map[string]time.Time // workflow -> last trigger time
}

// NewGitHubHandler creates a new GitHub handler. globalLimiter enforces the
// cross-workflow trigger budget; it may be nil to disable that budget.
func NewGitHubHandler(log logrus.FieldLogger, cfg GitHubConfig, globalLimiter GlobalTriggerRateLimiter) *GitHubHandler {
	h := newGitHubHandler(log.WithField("handler", "github"), cfg, []string{defaultAllowedRepository}, globalLimiter)
	h.guessRunByTime = true

	return h
}

// newGitHubHandler builds a handler that dispatches only to repositories, all
// of which must belong to the App installation's owner.
func newGitHubHandler(log logrus.FieldLogger, cfg GitHubConfig, repositories []string, globalLimiter GlobalTriggerRateLimiter) *GitHubHandler {
	h := &GitHubHandler{
		log:           log,
		apiBase:       githubAPIBase,
		token:         cfg.Token,
		httpClient:    &http.Client{CheckRedirect: sameOriginRedirects},
		globalLimiter: globalLimiter,
		repositories:  make(map[string]struct{}, len(repositories)),
		lastTrigger:   make(map[string]time.Time),
	}

	names := make([]string, 0, len(repositories))
	for _, repository := range repositories {
		if _, seen := h.repositories[repository]; !seen {
			names = append(names, path.Base(repository))
		}

		h.repositories[repository] = struct{}{}
	}

	switch {
	case cfg.Token != "" && cfg.App != nil:
		h.log.Warn("Both github.token and github.app are configured; using github.token")
	case cfg.App != nil:
		h.appTokens = newGitHubAppTokenSource(
			h.log,
			*cfg.App,
			githubAPIBase,
			names,
			map[string]string{"actions": "write"},
			h.httpClient,
		)
	}

	return h
}

func (h *GitHubHandler) repositoryAllowed(repository string) bool {
	_, ok := h.repositories[repository]

	return ok
}

// authorize sets the Authorization header on a GitHub API request, using the
// static token or a GitHub App installation token.
func (h *GitHubHandler) authorize(ctx context.Context, req *http.Request) error {
	token := h.token

	if h.appTokens != nil {
		appToken, err := h.appTokens.Token(ctx)
		if err != nil {
			return fmt.Errorf("getting GitHub App installation token: %w", err)
		}

		token = appToken
	}

	req.Header.Set("Authorization", "Bearer "+token)

	return nil
}

// reserveWorkflowCooldown atomically checks the cooldown and, when it has
// passed, starts a new one. release undoes the reservation after a failed
// dispatch.
func (h *GitHubHandler) reserveWorkflowCooldown(workflow string) (release func(), reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if reason := h.cooldownReason(workflow); reason != "" {
		return nil, reason
	}

	previous, hadPrevious := h.lastTrigger[workflow]
	reserved := time.Now()
	h.lastTrigger[workflow] = reserved

	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()

		if !h.lastTrigger[workflow].Equal(reserved) {
			return
		}

		if hadPrevious {
			h.lastTrigger[workflow] = previous
		} else {
			delete(h.lastTrigger, workflow)
		}
	}, ""
}

// cooldownReason returns why workflow is still cooling down, or "" when it
// may be triggered. The caller holds h.mu.
func (h *GitHubHandler) cooldownReason(workflow string) string {
	now := time.Now()

	last, ok := h.lastTrigger[workflow]
	if !ok {
		return ""
	}

	remaining := workflowCooldown - now.Sub(last)
	if remaining <= 0 {
		return ""
	}

	return fmt.Sprintf(
		"workflow %s was triggered %s ago, wait %s (cooldown: %s)",
		workflow, now.Sub(last).Round(time.Second), remaining.Round(time.Second), workflowCooldown,
	)
}

// recordTrigger records a successful trigger for the per-workflow cooldown.
func (h *GitHubHandler) recordTrigger(workflow string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.lastTrigger[workflow] = time.Now()
}

// ServeHTTP routes GitHub API requests.
func (h *GitHubHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/github")

	switch {
	case path == "/actions/trigger" && r.Method == http.MethodPost:
		h.handleTriggerWorkflow(w, r)
	case path == "/actions/run-status" && r.Method == http.MethodPost:
		h.handleRunStatus(w, r)
	default:
		http.Error(w, fmt.Sprintf("unknown github endpoint: %s %s", r.Method, path), http.StatusNotFound)
	}
}

func (h *GitHubHandler) handleTriggerWorkflow(w http.ResponseWriter, r *http.Request) {
	var req GitHubTriggerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: %v", err)
		return
	}

	if req.Repository == "" {
		writeError(w, http.StatusBadRequest, "repository is required")
		return
	}

	if req.Workflow == "" {
		writeError(w, http.StatusBadRequest, "workflow is required")
		return
	}

	if req.Ref == "" {
		req.Ref = "master"
	}

	if !h.repositoryAllowed(req.Repository) {
		writeError(w, http.StatusForbidden, "repository %q is not allowed", req.Repository)
		return
	}

	triggerResp, status, err := h.trigger(r.Context(), req)
	if err != nil {
		writeError(w, status, "%s", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(triggerResp)
}

// trigger dispatches req, enforcing the per-workflow cooldown and the global
// trigger budget. On failure it returns the HTTP status to report.
func (h *GitHubHandler) trigger(ctx context.Context, req GitHubTriggerRequest) (GitHubTriggerResponse, int, error) {
	// Per-workflow cooldown.
	release, reason := h.reserveWorkflowCooldown(req.Workflow)
	if reason != "" {
		h.log.WithFields(logrus.Fields{
			"workflow": req.Workflow,
			"reason":   reason,
		}).Warn("Build trigger rate limited")

		return GitHubTriggerResponse{}, http.StatusTooManyRequests, errors.New(reason)
	}

	dispatched := false
	defer func() {
		if !dispatched {
			release()
		}
	}()

	// Cross-workflow trigger budget.
	if h.globalLimiter != nil && !h.globalLimiter.Allow(globalTriggerKey) {
		h.log.WithField("workflow", req.Workflow).Warn("Build trigger rate limited: global trigger budget exhausted")

		return GitHubTriggerResponse{}, http.StatusTooManyRequests, errors.New("global trigger limit reached, try again later")
	}

	// Record time before dispatch so we can find the run.
	dispatchTime := time.Now().UTC()

	// Build GitHub API request.
	body := map[string]any{
		"ref":                req.Ref,
		"inputs":             req.Inputs,
		"return_run_details": true,
	}

	jsonBody, err := json.Marshal(body)
	if err != nil {
		return GitHubTriggerResponse{}, http.StatusInternalServerError, fmt.Errorf("failed to marshal request: %w", err)
	}

	dispatchURL := fmt.Sprintf("%s/repos/%s/actions/workflows/%s/dispatches", h.apiBase, req.Repository, req.Workflow)

	ghReq, err := http.NewRequestWithContext(ctx, http.MethodPost, dispatchURL, bytes.NewReader(jsonBody))
	if err != nil {
		return GitHubTriggerResponse{}, http.StatusInternalServerError, fmt.Errorf("failed to create request: %w", err)
	}

	ghReq.Header.Set("Accept", "application/vnd.github.v3+json")
	ghReq.Header.Set("Content-Type", "application/json")

	if err := h.authorize(ctx, ghReq); err != nil {
		h.log.WithError(err).Error("GitHub authentication failed")

		return GitHubTriggerResponse{}, http.StatusBadGateway, fmt.Errorf("github authentication failed: %w", err)
	}

	resp, err := h.httpClient.Do(ghReq)
	if err != nil {
		return GitHubTriggerResponse{}, http.StatusBadGateway, fmt.Errorf("github request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		respBody, _ := io.ReadAll(resp.Body)

		h.log.WithFields(logrus.Fields{
			"status":     resp.StatusCode,
			"repository": req.Repository,
			"workflow":   req.Workflow,
			"response":   string(respBody),
		}).Error("GitHub workflow dispatch failed")

		return GitHubTriggerResponse{}, http.StatusBadGateway, fmt.Errorf("github returned status %d: %s", resp.StatusCode, string(respBody))
	}

	dispatched = true

	triggerResp := GitHubTriggerResponse{
		WorkflowURL: fmt.Sprintf("https://github.com/%s/actions/workflows/%s", req.Repository, req.Workflow),
	}

	var details struct {
		WorkflowRunID int64  `json:"workflow_run_id"`
		HTMLURL       string `json:"html_url"`
	}

	if resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&details) == nil && details.WorkflowRunID > 0 {
		triggerResp.RunID = details.WorkflowRunID
		triggerResp.RunURL = details.HTMLURL
	} else if h.guessRunByTime {
		// GitHub did not return the run, so fall back to the newest run
		// created after the dispatch, which a concurrent dispatch can win.
		if run := h.findTriggeredRun(ctx, req.Repository, req.Workflow, dispatchTime); run != nil {
			triggerResp.RunID = run.ID
			triggerResp.RunURL = run.HTMLURL
		}
	}

	inputNames := make([]string, 0, len(req.Inputs))
	for name := range req.Inputs {
		inputNames = append(inputNames, name)
	}

	sort.Strings(inputNames)

	h.log.WithFields(logrus.Fields{
		"repository": req.Repository,
		"workflow":   req.Workflow,
		"ref":        req.Ref,
		"inputs":     inputNames,
		"run_id":     triggerResp.RunID,
		"run_url":    triggerResp.RunURL,
	}).Info("Triggered GitHub workflow")

	return triggerResp, http.StatusOK, nil
}

func (h *GitHubHandler) handleRunStatus(w http.ResponseWriter, r *http.Request) {
	var req GitHubRunStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: %v", err)
		return
	}

	if req.Repository == "" || req.RunID == 0 {
		writeError(w, http.StatusBadRequest, "repository and run_id are required")
		return
	}

	if !h.repositoryAllowed(req.Repository) {
		writeError(w, http.StatusForbidden, "repository %q is not allowed", req.Repository)
		return
	}

	run, err := h.getRun(r.Context(), req.Repository, req.RunID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "failed to get run status: %v", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(GitHubRunStatusResponse{
		RunID:      run.ID,
		Status:     run.Status,
		Conclusion: run.Conclusion,
		HTMLURL:    run.HTMLURL,
	})
}

// findTriggeredRun polls GitHub to find the workflow run created after dispatchTime.
// It lists recent runs and compares timestamps client-side rather than relying on
// the GitHub API's created filter syntax.
func (h *GitHubHandler) findTriggeredRun(ctx context.Context, repo, workflow string, after time.Time) *gitHubWorkflowRun {
	deadline := time.After(runFindTimeout)
	listURL := fmt.Sprintf(
		"%s/repos/%s/actions/workflows/%s/runs?event=workflow_dispatch&per_page=5",
		h.apiBase, repo, workflow,
	)

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-deadline:
			h.log.Warn("Timed out finding triggered workflow run")
			return nil
		default:
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
		if err != nil {
			return nil
		}

		req.Header.Set("Accept", "application/vnd.github.v3+json")

		if err := h.authorize(ctx, req); err != nil {
			h.log.WithError(err).Warn("GitHub authentication failed while finding triggered run")
			return nil
		}

		resp, err := h.httpClient.Do(req)
		if err != nil {
			return nil
		}

		var result struct {
			WorkflowRuns []gitHubWorkflowRun `json:"workflow_runs"`
		}

		err = json.NewDecoder(resp.Body).Decode(&result)
		_ = resp.Body.Close()

		if err != nil {
			return nil
		}

		// Find the most recent run created after our dispatch time.
		for i := range result.WorkflowRuns {
			run := &result.WorkflowRuns[i]

			createdAt, err := time.Parse(time.RFC3339, run.CreatedAt)
			if err != nil {
				continue
			}

			if createdAt.After(after) || createdAt.Equal(after) {
				h.log.WithFields(logrus.Fields{
					"run_id": run.ID,
					"status": run.Status,
					"url":    run.HTMLURL,
				}).Info("Found triggered workflow run")

				return run
			}
		}

		time.Sleep(runFindInterval)
	}
}

// getRun fetches a specific workflow run by ID.
func (h *GitHubHandler) getRun(ctx context.Context, repo string, runID int64) (*gitHubWorkflowRun, error) {
	url := fmt.Sprintf("%s/repos/%s/actions/runs/%d", h.apiBase, repo, runID)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}

	req.Header.Set("Accept", "application/vnd.github.v3+json")

	if err := h.authorize(ctx, req); err != nil {
		return nil, err
	}

	resp, err := h.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("github returned %d: %s", resp.StatusCode, string(body))
	}

	var run gitHubWorkflowRun
	if err := json.NewDecoder(resp.Body).Decode(&run); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}

	return &run, nil
}

func writeError(w http.ResponseWriter, status int, format string, args ...any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": fmt.Sprintf(format, args...),
	})
}
