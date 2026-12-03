package serverapi

import (
	"time"

	"github.com/ethpandaops/panda/pkg/sandbox"
	"github.com/ethpandaops/panda/pkg/types"
)

// APIDocResponse is the response for the python://ethpandaops resource.
type APIDocResponse struct {
	Library     string                     `json:"library"`
	Description string                     `json:"description"`
	Modules     map[string]types.ModuleDoc `json:"modules"`
}

type DatasourcesResponse struct {
	Datasources []types.DatasourceInfo `json:"datasources"`
}

type ProxyAuthMetadataResponse struct {
	Enabled   bool   `json:"enabled"`
	Mode      string `json:"mode,omitempty"`
	IssuerURL string `json:"issuer_url,omitempty"`
	ClientID  string `json:"client_id,omitempty"`
	Resource  string `json:"resource,omitempty"`
}

// AuthStatusResponse reports the server's credential state. It deliberately
// carries no tokens — the access and refresh tokens never leave the server.
type AuthStatusResponse struct {
	Enabled              bool       `json:"enabled"`
	Authenticated        bool       `json:"authenticated"`
	IssuerURL            string     `json:"issuer_url,omitempty"`
	ClientID             string     `json:"client_id,omitempty"`
	Resource             string     `json:"resource,omitempty"`
	ExpiresAt            *time.Time `json:"expires_at,omitempty"`
	Expired              bool       `json:"expired"`
	RefreshTokenPresent  bool       `json:"refresh_token_present"`
	RefreshTokenIssuedAt *time.Time `json:"refresh_token_issued_at,omitempty"`
	CredentialsPath      string     `json:"credentials_path,omitempty"`
}

// AuthLoginResponse is returned when a device-authorization login is started.
// Only the user-facing verification details are exposed; the device code is
// retained server-side and exchanged for tokens by the server's poller.
type AuthLoginResponse struct {
	Enabled                 bool   `json:"enabled"`
	VerificationURI         string `json:"verification_uri,omitempty"`
	VerificationURIComplete string `json:"verification_uri_complete,omitempty"`
	UserCode                string `json:"user_code,omitempty"`
	ExpiresIn               int    `json:"expires_in,omitempty"`
	Interval                int    `json:"interval,omitempty"`
}

// AuthLoginState is the state of an in-flight device-authorization login.
type AuthLoginState string

const (
	// AuthLoginPending means the user has not yet approved the device login.
	AuthLoginPending AuthLoginState = "pending"
	// AuthLoginAuthenticated means the login completed and tokens were stored.
	AuthLoginAuthenticated AuthLoginState = "authenticated"
	// AuthLoginError means the login failed (denied, expired, or provider error).
	AuthLoginError AuthLoginState = "error"
	// AuthLoginNone means no login is in flight.
	AuthLoginNone AuthLoginState = "none"
)

// AuthLoginStateResponse reports progress of an in-flight device login so the
// CLI can poll for completion.
type AuthLoginStateResponse struct {
	State AuthLoginState `json:"state"`
	Error string         `json:"error,omitempty"`
}

type ResourceResponse struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mime_type"`
	Content  string `json:"content"`
}

// ResourceInfo describes a single static resource.
type ResourceInfo struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mime_type,omitempty"`
}

// ResourceTemplateInfo describes a resource template with URI parameters.
type ResourceTemplateInfo struct {
	URITemplate string `json:"uri_template"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mime_type,omitempty"`
}

// ListResourcesResponse is the response for GET /api/v1/resources.
type ListResourcesResponse struct {
	Resources []ResourceInfo         `json:"resources"`
	Templates []ResourceTemplateInfo `json:"templates,omitempty"`
}

// ResourceCandidate is a ranked path-resolution result attached to a read miss
// to help the caller find the right resource path.
type ResourceCandidate struct {
	URI         string  `json:"uri"`
	Title       string  `json:"title,omitempty"`
	Description string  `json:"description,omitempty"`
	Kind        string  `json:"kind"`
	Score       float64 `json:"score"`
}

// ReadResourceError is the error body returned when a resource read misses; it
// carries discovery candidates so the caller can find the right path.
type ReadResourceError struct {
	Error      string              `json:"error"`
	Candidates []ResourceCandidate `json:"candidates,omitempty"`
}

type RuntimeStorageUploadResponse struct {
	Key  string `json:"key"`
	URL  string `json:"url"`
	Path string `json:"path,omitempty"`
}

type RuntimeStorageFile struct {
	Key          string `json:"key"`
	Size         int64  `json:"size"`
	LastModified string `json:"last_modified,omitempty"`
	URL          string `json:"url,omitempty"`
}

type RuntimeStorageListResponse struct {
	Files []RuntimeStorageFile `json:"files"`
}

type RuntimeStorageURLResponse struct {
	Key string `json:"key"`
	URL string `json:"url"`
}

type SearchExampleResult struct {
	CategoryKey     string  `json:"category_key"`
	CategoryName    string  `json:"category_name"`
	ExampleName     string  `json:"example_name"`
	Description     string  `json:"description"`
	Query           string  `json:"query"`
	Target          string  `json:"target"`
	Dataset         string  `json:"dataset,omitempty"`
	SimilarityScore float64 `json:"similarity_score"`
}

type SearchExamplesResponse struct {
	Type                string                 `json:"type"`
	Query               string                 `json:"query"`
	CategoryFilter      string                 `json:"category_filter,omitempty"`
	DatasetFilter       string                 `json:"dataset_filter,omitempty"`
	TotalMatches        int                    `json:"total_matches"`
	Results             []*SearchExampleResult `json:"results"`
	AvailableCategories []string               `json:"available_categories"`
	Guidance            []string               `json:"guidance,omitempty"`
}

type SearchRunbookResult struct {
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	Tags            []string `json:"tags"`
	Prerequisites   []string `json:"prerequisites"`
	Ref             string   `json:"ref"`
	FilePath        string   `json:"file_path"`
	SimilarityScore float64  `json:"similarity_score"`
}

type SearchRunbooksResponse struct {
	Type          string                 `json:"type"`
	Query         string                 `json:"query"`
	TagFilter     string                 `json:"tag_filter,omitempty"`
	TotalMatches  int                    `json:"total_matches"`
	Results       []*SearchRunbookResult `json:"results"`
	AvailableTags []string               `json:"available_tags"`
}

type SearchEIPResult struct {
	Number          int     `json:"number"`
	Title           string  `json:"title"`
	Description     string  `json:"description"`
	Author          string  `json:"author,omitempty"`
	Status          string  `json:"status"`
	Type            string  `json:"type"`
	Category        string  `json:"category,omitempty"`
	Created         string  `json:"created,omitempty"`
	URL             string  `json:"url"`
	Ref             string  `json:"ref"`
	SimilarityScore float64 `json:"similarity_score"`
}

type SearchEIPsResponse struct {
	Type                string             `json:"type"`
	Query               string             `json:"query"`
	StatusFilter        string             `json:"status_filter,omitempty"`
	CategoryFilter      string             `json:"category_filter,omitempty"`
	TypeFilter          string             `json:"type_filter,omitempty"`
	TotalMatches        int                `json:"total_matches"`
	Results             []*SearchEIPResult `json:"results"`
	AvailableStatuses   []string           `json:"available_statuses"`
	AvailableCategories []string           `json:"available_categories"`
	AvailableTypes      []string           `json:"available_types"`
}

// SearchSpecResult represents a single consensus spec search result.
type SearchSpecResult struct {
	Fork            string  `json:"fork"`
	Topic           string  `json:"topic"`
	Title           string  `json:"title"`
	URL             string  `json:"url"`
	Ref             string  `json:"ref"`
	SimilarityScore float64 `json:"similarity_score"`
}

// SearchConstantResult represents a single spec constant search result.
type SearchConstantResult struct {
	Name            string  `json:"name"`
	Value           string  `json:"value"`
	Fork            string  `json:"fork"`
	SimilarityScore float64 `json:"similarity_score"`
}

// SearchSpecsResponse is the response for consensus spec search.
type SearchSpecsResponse struct {
	Type           string                  `json:"type"`
	Query          string                  `json:"query"`
	ForkFilter     string                  `json:"fork_filter,omitempty"`
	TotalMatches   int                     `json:"total_matches"`
	Specs          []*SearchSpecResult     `json:"specs"`
	Constants      []*SearchConstantResult `json:"constants,omitempty"`
	AvailableForks []string                `json:"available_forks"`
}

type ExecuteRequest struct {
	Code      string `json:"code"`
	Timeout   int    `json:"timeout,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

type ExecuteResponse struct {
	Stdout              string                `json:"stdout,omitempty"`
	Stderr              string                `json:"stderr,omitempty"`
	ExitCode            int                   `json:"exit_code"`
	ExecutionID         string                `json:"execution_id"`
	OutputFiles         []string              `json:"output_files,omitempty"`
	Metrics             map[string]any        `json:"metrics,omitempty"`
	DurationSeconds     float64               `json:"duration_seconds"`
	SessionID           string                `json:"session_id,omitempty"`
	SessionFiles        []sandbox.SessionFile `json:"session_files,omitempty"`
	SessionTTLRemaining string                `json:"session_ttl_remaining,omitempty"`
}

type SessionResponse struct {
	SessionID      string                `json:"session_id"`
	CreatedAt      time.Time             `json:"created_at"`
	LastUsed       time.Time             `json:"last_used"`
	TTLRemaining   string                `json:"ttl_remaining"`
	WorkspaceFiles []sandbox.SessionFile `json:"workspace_files,omitempty"`
}

type ListSessionsResponse struct {
	Sessions    []SessionResponse `json:"sessions"`
	Total       int               `json:"total"`
	MaxSessions int               `json:"max_sessions"`
}

type CreateSessionResponse struct {
	SessionID    string `json:"session_id"`
	TTLRemaining string `json:"ttl_remaining,omitempty"`
}

// BuildTriggerRequest is the request for POST /api/v1/build/trigger.
type BuildTriggerRequest struct {
	// Client is the client name (e.g. "geth", "lighthouse", "prysm").
	Client string `json:"client"`
	// Repository is the source repository override (optional).
	Repository string `json:"repository,omitempty"`
	// Ref is the branch, tag, or SHA to build from (optional).
	Ref string `json:"ref,omitempty"`
	// DockerTag is the target docker tag override (optional).
	DockerTag string `json:"docker_tag,omitempty"`
}

// BuildTriggerResponse is the response from POST /api/v1/build/trigger.
type BuildTriggerResponse struct {
	// WorkflowURL is the URL to the GitHub Actions workflow page.
	WorkflowURL string `json:"workflow_url"`
	// Client is the client that was built.
	Client string `json:"client"`
	// Workflow is the workflow filename that was triggered.
	Workflow string `json:"workflow"`
	// RunID is the GitHub Actions run ID (0 if not yet available).
	RunID int64 `json:"run_id,omitempty"`
	// RunURL is the direct URL to the specific workflow run.
	RunURL string `json:"run_url,omitempty"`
}

// BuildStatusRequest is the request for POST /api/v1/build/status.
type BuildStatusRequest struct {
	RunID int64 `json:"run_id"`
}

// BuildStatusResponse is the response from POST /api/v1/build/status.
type BuildStatusResponse struct {
	RunID      int64  `json:"run_id"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HTMLURL    string `json:"html_url"`
}

// WorkflowListResponse is the response from GET /api/v1/workflows: the
// workflows the caller may dispatch.
type WorkflowListResponse struct {
	Workflows []WorkflowSummary `json:"workflows"`
}

// WorkflowSummary describes a dispatchable workflow and the inputs it accepts.
type WorkflowSummary struct {
	ID          string                 `json:"id"`
	Description string                 `json:"description,omitempty"`
	Repository  string                 `json:"repository"`
	Workflow    string                 `json:"workflow"`
	Ref         string                 `json:"ref"`
	Inputs      []WorkflowInputSummary `json:"inputs,omitempty"`
}

// WorkflowInputSummary describes one input a workflow accepts. At most one of
// Value, Enum, Pattern or Format is set.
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

// WorkflowDispatchRequest is the request for POST /api/v1/workflows/dispatch.
type WorkflowDispatchRequest struct {
	Workflow string            `json:"workflow"`
	Inputs   map[string]string `json:"inputs,omitempty"`
}

// WorkflowDispatchResponse is the response from POST /api/v1/workflows/dispatch.
type WorkflowDispatchResponse struct {
	WorkflowURL string `json:"workflow_url"`
	RunID       int64  `json:"run_id,omitempty"`
	RunURL      string `json:"run_url,omitempty"`
}

// WorkflowRunStatusRequest is the request for POST /api/v1/workflows/run-status.
type WorkflowRunStatusRequest struct {
	Workflow string `json:"workflow"`
	RunID    int64  `json:"run_id"`
}

// WorkflowRunStatusResponse is the response from POST /api/v1/workflows/run-status.
type WorkflowRunStatusResponse struct {
	RunID      int64  `json:"run_id"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HTMLURL    string `json:"html_url"`
}
