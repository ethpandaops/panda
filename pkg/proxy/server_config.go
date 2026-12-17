package proxy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/jsonschema-go/jsonschema"
	"gopkg.in/yaml.v3"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/auth"
	"github.com/ethpandaops/panda/pkg/configpath"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
	"github.com/ethpandaops/panda/pkg/types"
)

// ServerConfig is the configuration for the proxy server.
// This is the single configuration schema used for both local and K8s deployments.
type ServerConfig struct {
	// Server holds HTTP server configuration.
	Server HTTPServerConfig `yaml:"server"`

	// Auth holds authentication configuration.
	Auth AuthConfig `yaml:"auth"`

	// Authorization holds Cedar policies evaluated alongside allowed_orgs.
	Authorization AuthorizationConfig `yaml:"authorization,omitempty"`

	// ClickHouse holds ClickHouse cluster configurations.
	ClickHouse []ClickHouseClusterConfig `yaml:"clickhouse,omitempty"`

	// Prometheus holds Prometheus instance configurations.
	Prometheus []PrometheusInstanceConfig `yaml:"prometheus,omitempty"`

	// Loki is no longer supported. A config that still sets it starts with a
	// warning and the block is ignored.
	Loki any `yaml:"loki,omitempty"`

	// EthNode holds Ethereum node API access configuration.
	EthNode *EthNodeInstanceConfig `yaml:"ethnode,omitempty"`

	// Faucet holds the dedicated basic-auth credential for the per-network
	// agent faucet ingress. Optional: when omitted the ethnode credential is
	// used, keeping the faucet in the same access ring as the nodes. Set it to
	// give the faucet its own credential so proxy access can be rotated or
	// revoked independently of node access.
	Faucet *FaucetInstanceConfig `yaml:"faucet,omitempty"`

	// Benchmarkoor holds benchmarkoor API instance configurations.
	Benchmarkoor []BenchmarkoorInstanceConfig `yaml:"benchmarkoor,omitempty"`

	// DevnetServices configures the /devnet relay to devnet service APIs
	// (spamoor, assertoor, upgradoor).
	DevnetServices *DevnetServicesConfig `yaml:"devnet_services,omitempty"`

	// RateLimiting holds rate limiting configuration.
	RateLimiting RateLimitConfig `yaml:"rate_limiting"`

	// Audit holds audit logging configuration.
	Audit AuditConfig `yaml:"audit"`

	// Metrics holds Prometheus metrics configuration.
	Metrics MetricsConfig `yaml:"metrics"`

	// Embedding holds optional embedding API configuration (v1 route: /embed).
	Embedding *EmbeddingConfig `yaml:"embedding,omitempty"`

	// EmbeddingV2 holds optional configuration for the v2/v3 embedding routes.
	// v3 is a protocol upgrade over the same fixed-dimensional embedding space.
	EmbeddingV2 *EmbeddingConfig `yaml:"embedding_v2,omitempty"`

	// GitHub holds optional GitHub API configuration for triggering workflows.
	GitHub *GitHubAPIConfig `yaml:"github,omitempty"`

	// Uploads holds optional R2 (S3-compatible) object-store config backing the
	// /uploads route (`panda upload`).
	Uploads *UploadsConfig `yaml:"uploads,omitempty"`

	// Access is the list GET /infrastructure serves to signed-in clients for
	// 'panda kube setup' and 'panda ssh': issuers, clients, clusters and SSH
	// settings, and no credentials.
	Access []AccessEntry `yaml:"access,omitempty"`
}

// AccessEntry is an access list entry and the groups it is served to.
type AccessEntry struct {
	access.Entry `yaml:",inline"`

	// Groups limits the entry to callers whose identity carries at least one
	// of these groups: an OIDC token's groups (or orgs) claim, or a GitHub
	// user's orgs. An entry without a groups key is served to every caller,
	// and one whose groups key is empty to none. The groups themselves are
	// never served.
	Groups []string `yaml:"groups,omitempty"`
}

type accessEntryFields AccessEntry

// UnmarshalYAML decodes an entry strictly, so a misspelled key such as
// "group" fails the config instead of serving the entry to every caller.
func (e *AccessEntry) UnmarshalYAML(node *yaml.Node) error {
	data, err := yaml.Marshal(node)
	if err != nil {
		return err
	}

	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)

	if err := decoder.Decode((*accessEntryFields)(e)); err != nil {
		return fmt.Errorf("access entry at line %d: %w", node.Line, err)
	}

	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == "groups" && e.Groups == nil {
			e.Groups = []string{}
		}
	}

	return nil
}

// UploadsConfig configures the R2 bucket that backs the /uploads route.
type UploadsConfig struct {
	Bucket          string `yaml:"bucket"`
	KeyPrefix       string `yaml:"key_prefix,omitempty"`
	PublicBaseURL   string `yaml:"public_base_url"`
	Endpoint        string `yaml:"endpoint"`
	AccessKeyID     string `yaml:"access_key_id"`
	SecretAccessKey string `yaml:"secret_access_key"`
	MaxObjectBytes  int64  `yaml:"max_object_bytes,omitempty"`

	// Team enables `panda upload --team`: objects published under a separate
	// key prefix, served from an Access-protected domain instead of the public
	// one. Both fields must be set together; omit them to disable.
	TeamKeyPrefix string `yaml:"team_key_prefix,omitempty"`
	TeamBaseURL   string `yaml:"team_base_url,omitempty"`

	// RenderHTML serves uploaded text/html inline instead of forcing download.
	// Enable only after the bucket domain has the Cloudflare CSP-sandbox rule
	// (see UploadsConfig.RenderHTML in pkg/proxy/handlers).
	RenderHTML bool `yaml:"render_html,omitempty"`

	// AllowedOrgs lists the groups allowed to use /uploads. Empty denies every
	// authenticated user; "*" allows all of them.
	AllowedOrgs []string `yaml:"allowed_orgs,omitempty"`
}

// ToUploadsHandlerConfig maps the uploads block to its handler config, or nil
// when uploads are not configured.
func (c *ServerConfig) ToUploadsHandlerConfig() *handlers.UploadsConfig {
	if c.Uploads == nil {
		return nil
	}

	return &handlers.UploadsConfig{
		Bucket:         c.Uploads.Bucket,
		KeyPrefix:      normalizeKeyPrefix(c.Uploads.KeyPrefix),
		PublicBaseURL:  c.Uploads.PublicBaseURL,
		Endpoint:       c.Uploads.Endpoint,
		AccessKeyID:    c.Uploads.AccessKeyID,
		SecretKey:      c.Uploads.SecretAccessKey,
		MaxObjectBytes: c.Uploads.MaxObjectBytes,
		TeamKeyPrefix:  normalizeKeyPrefix(c.Uploads.TeamKeyPrefix),
		TeamBaseURL:    c.Uploads.TeamBaseURL,
		RenderHTML:     c.Uploads.RenderHTML,
	}
}

// normalizeKeyPrefix ensures a non-empty prefix ends with exactly one slash.
func normalizeKeyPrefix(p string) string {
	if p = strings.TrimSpace(p); p == "" {
		return ""
	}

	return strings.TrimRight(p, "/") + "/"
}

// AuthorizationConfig holds the Cedar policies the proxy evaluates on every
// request, together with the permits compiled from allowed_orgs. Policies are
// validated against PolicySchema at startup.
type AuthorizationConfig struct {
	Policies string `yaml:"policies,omitempty"`
}

// GitHubAPIConfig holds GitHub API configuration for the proxy. Set either
// Token or App; when both are set, Token is used.
type GitHubAPIConfig struct {
	// Token is a GitHub personal access token or app token with actions:write permission.
	Token string `yaml:"token"`

	// App authenticates as a GitHub App installation instead of with Token.
	App *GitHubAppAuthConfig `yaml:"app,omitempty"`

	// AllowedOrgs lists the groups allowed to use /github (builds and
	// workflow triggers). Empty denies every authenticated user; "*" allows
	// all of them.
	AllowedOrgs []string `yaml:"allowed_orgs,omitempty"`

	// Workflows are the only workflows /workflows can dispatch. Who may
	// dispatch or read each one is decided by authorization.policies on
	// Workflow::"<id>".
	Workflows []GitHubWorkflowConfig `yaml:"workflows,omitempty"`
}

// GitHubWorkflowConfig is one dispatchable workflow.
type GitHubWorkflowConfig struct {
	ID          string                               `yaml:"id"`
	Description string                               `yaml:"description,omitempty"`
	Repository  string                               `yaml:"repository"`
	Workflow    string                               `yaml:"workflow"`
	Ref         string                               `yaml:"ref"`
	Inputs      map[string]GitHubWorkflowInputConfig `yaml:"inputs,omitempty"`
}

// GitHubWorkflowInputConfig constrains one workflow_dispatch input. Set
// exactly one of Value, Enum, Pattern or Schema. Inputs that are not listed
// cannot be passed and keep the workflow's default.
type GitHubWorkflowInputConfig struct {
	Description string `yaml:"description,omitempty"`
	Required    bool   `yaml:"required,omitempty"`
	// MaxLength caps the value in bytes (default 4096).
	MaxLength int `yaml:"max_length,omitempty"`
	// Value is always sent; callers may omit it or pass the same value.
	Value *string `yaml:"value,omitempty"`
	// Enum lists the allowed values.
	Enum []string `yaml:"enum,omitempty"`
	// Pattern is a regular expression the whole value must match.
	Pattern string `yaml:"pattern,omitempty"`
	// Schema is a JSON Schema the value must satisfy once parsed as Format.
	Schema map[string]any `yaml:"schema,omitempty"`
	// Format is "json" (default) or "yaml", and only applies with Schema.
	Format string `yaml:"format,omitempty"`
}

var (
	workflowIDPattern         = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	workflowRepositoryPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	workflowFilePattern       = regexp.MustCompile(`^[A-Za-z0-9_.-]+\.ya?ml$`)
	workflowSelectorPattern   = regexp.MustCompile(`\{([a-z_][a-z0-9_]*)\}`)
)

// ToWorkflows validates the workflows and converts them for the handler.
func (c *GitHubAPIConfig) ToWorkflows() ([]handlers.Workflow, error) {
	if c == nil {
		return nil, nil
	}

	workflows := make([]handlers.Workflow, 0, len(c.Workflows))
	seen := make(map[string]struct{}, len(c.Workflows))
	owner := ""

	for _, cfg := range c.Workflows {
		if !workflowIDPattern.MatchString(cfg.ID) {
			return nil, fmt.Errorf("github.workflows: id %q must match %s", cfg.ID, workflowIDPattern)
		}

		if _, dup := seen[cfg.ID]; dup {
			return nil, fmt.Errorf("github.workflows: duplicate id %q", cfg.ID)
		}

		seen[cfg.ID] = struct{}{}

		if !workflowRepositoryPattern.MatchString(cfg.Repository) {
			return nil, fmt.Errorf("github.workflows[%s]: repository must be owner/name", cfg.ID)
		}

		repoOwner := strings.SplitN(cfg.Repository, "/", 2)[0]
		if owner != "" && !strings.EqualFold(owner, repoOwner) && c.App.IsSet() {
			return nil, fmt.Errorf("github.workflows[%s]: every repository must belong to the App installation's owner %q", cfg.ID, owner)
		}

		owner = repoOwner

		selector := ""
		if placeholders := workflowSelectorPattern.FindAllStringSubmatch(cfg.Workflow, -1); len(placeholders) > 0 {
			if len(placeholders) > 1 {
				return nil, fmt.Errorf("github.workflows[%s]: workflow may contain at most one {input}", cfg.ID)
			}

			selector = placeholders[0][1]

			input, declared := cfg.Inputs[selector]
			if !declared || (len(input.Enum) == 0 && input.Pattern == "") {
				return nil, fmt.Errorf("github.workflows[%s]: {%s} must name an input with enum or pattern", cfg.ID, selector)
			}
		}

		if !workflowFilePattern.MatchString(workflowSelectorPattern.ReplaceAllString(cfg.Workflow, "x")) {
			return nil, fmt.Errorf("github.workflows[%s]: workflow must be a file name under .github/workflows", cfg.ID)
		}

		if strings.TrimSpace(cfg.Ref) == "" {
			return nil, fmt.Errorf("github.workflows[%s]: ref is required", cfg.ID)
		}

		inputs := make(map[string]handlers.WorkflowInput, len(cfg.Inputs))

		for name, inputCfg := range cfg.Inputs {
			input, err := inputCfg.toWorkflowInput()
			if err != nil {
				return nil, fmt.Errorf("github.workflows[%s].inputs.%s: %w", cfg.ID, name, err)
			}

			if name == selector {
				input.Required = true
			}

			inputs[name] = input
		}

		workflows = append(workflows, handlers.Workflow{
			ID:          cfg.ID,
			Description: cfg.Description,
			Repository:  cfg.Repository,
			File:        cfg.Workflow,
			Selector:    selector,
			Ref:         cfg.Ref,
			Inputs:      inputs,
		})
	}

	return workflows, nil
}

func (c GitHubWorkflowInputConfig) toWorkflowInput() (handlers.WorkflowInput, error) {
	input := handlers.WorkflowInput{
		Description: c.Description,
		Required:    c.Required,
		MaxLength:   c.MaxLength,
		Value:       c.Value,
		Enum:        c.Enum,
		Format:      c.Format,
	}

	constraints := 0
	for _, set := range []bool{c.Value != nil, len(c.Enum) > 0, c.Pattern != "", c.Schema != nil} {
		if set {
			constraints++
		}
	}

	if constraints != 1 {
		return input, fmt.Errorf("set exactly one of value, enum, pattern or schema")
	}

	if c.MaxLength < 0 {
		return input, fmt.Errorf("max_length must not be negative")
	}

	if c.Format != "" && c.Schema == nil {
		return input, fmt.Errorf("format only applies with schema")
	}

	if c.Format != "" && c.Format != "json" && c.Format != "yaml" {
		return input, fmt.Errorf("format must be json or yaml")
	}

	if c.Pattern != "" {
		pattern, err := regexp.Compile(`^(?:` + c.Pattern + `)$`)
		if err != nil {
			return input, fmt.Errorf("pattern: %w", err)
		}

		input.Pattern = pattern
	}

	if c.Schema != nil {
		raw, err := json.Marshal(c.Schema)
		if err != nil {
			return input, fmt.Errorf("schema: %w", err)
		}

		var schema jsonschema.Schema
		if err := json.Unmarshal(raw, &schema); err != nil {
			return input, fmt.Errorf("schema: %w", err)
		}

		resolved, err := schema.Resolve(nil)
		if err != nil {
			return input, fmt.Errorf("schema: %w", err)
		}

		input.Schema = resolved
	}

	return input, nil
}

// GitHubAppAuthConfig holds GitHub App credentials. The App needs the
// "Actions: read and write" repository permission and must be installed on the
// repository the proxy dispatches workflows to.
type GitHubAppAuthConfig struct {
	// AppID is the GitHub App's numeric ID.
	AppID string `yaml:"app_id"`

	// InstallationID is the numeric ID of the App's installation on the org.
	InstallationID string `yaml:"installation_id"`

	// PrivateKey is the App's private key, either PEM or base64-encoded PEM.
	PrivateKey string `yaml:"private_key,omitempty"`

	// PrivateKeyFile is a path to a PEM file holding the App's private key.
	PrivateKeyFile string `yaml:"private_key_file,omitempty"`
}

// IsSet reports whether any App setting is present.
func (c *GitHubAppAuthConfig) IsSet() bool {
	return c != nil && (strings.TrimSpace(c.AppID) != "" ||
		strings.TrimSpace(c.InstallationID) != "" ||
		strings.TrimSpace(c.PrivateKey) != "" ||
		strings.TrimSpace(c.PrivateKeyFile) != "")
}

// ToHandlerConfig parses the App settings into the handler config, loading and
// parsing the private key.
func (c *GitHubAppAuthConfig) ToHandlerConfig() (*handlers.GitHubAppConfig, error) {
	appID, err := strconv.ParseInt(strings.TrimSpace(c.AppID), 10, 64)
	if err != nil || appID <= 0 {
		return nil, fmt.Errorf("github.app.app_id must be a positive integer")
	}

	installationID, err := strconv.ParseInt(strings.TrimSpace(c.InstallationID), 10, 64)
	if err != nil || installationID <= 0 {
		return nil, fmt.Errorf("github.app.installation_id must be a positive integer")
	}

	keyPEM := strings.TrimSpace(c.PrivateKey)
	keyFile := strings.TrimSpace(c.PrivateKeyFile)

	switch {
	case keyPEM != "" && keyFile != "":
		return nil, fmt.Errorf("github.app.private_key and github.app.private_key_file are mutually exclusive")
	case keyFile != "":
		data, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, fmt.Errorf("reading github.app.private_key_file: %w", err)
		}

		keyPEM = strings.TrimSpace(string(data))
	case keyPEM == "":
		return nil, fmt.Errorf("github.app.private_key or github.app.private_key_file is required")
	}

	if !strings.HasPrefix(keyPEM, "-----BEGIN") {
		decoded, err := base64.StdEncoding.DecodeString(keyPEM)
		if err != nil {
			return nil, fmt.Errorf("github.app private key is neither PEM nor base64-encoded PEM")
		}

		keyPEM = string(decoded)
	}

	key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(keyPEM))
	if err != nil {
		return nil, fmt.Errorf("parsing github.app private key: %w", err)
	}

	return &handlers.GitHubAppConfig{
		AppID:          appID,
		InstallationID: installationID,
		PrivateKey:     key,
	}, nil
}

// HTTPServerConfig holds HTTP server configuration.
type HTTPServerConfig struct {
	// ListenAddr is the address to listen on (default: ":18081").
	ListenAddr string `yaml:"listen_addr,omitempty"`

	// ReadTimeout is the maximum duration for reading the entire request.
	ReadTimeout time.Duration `yaml:"read_timeout,omitempty"`

	// WriteTimeout is the maximum duration before timing out writes of the response.
	WriteTimeout time.Duration `yaml:"write_timeout,omitempty"`

	// IdleTimeout is the maximum amount of time to wait for the next request.
	IdleTimeout time.Duration `yaml:"idle_timeout,omitempty"`
}

// AuthConfig holds authentication configuration for the proxy.
type AuthConfig struct {
	// Mode is the authentication mode.
	Mode AuthMode `yaml:"mode"`

	// IssuerURL is the proxy's own issuer URL (mode 'oauth'), advertised to
	// clients for login discovery.
	IssuerURL string `yaml:"issuer_url,omitempty"`

	// ClientID is the client identifier advertised to clients (mode 'oauth').
	ClientID string `yaml:"client_id,omitempty"`

	// Issuers are the trusted external OIDC issuers (mode 'oidc'). A bearer token
	// is accepted if it verifies against ANY of them, letting the proxy trust
	// e.g. humans on one IdP and CI service accounts on another. The first issuer
	// is advertised to clients for interactive login.
	Issuers []OIDCIssuerConfig `yaml:"issuers,omitempty"`

	// GitHub configures the GitHub OAuth app used for user authentication.
	GitHub *auth.GitHubConfig `yaml:"github,omitempty"`

	// AllowedOrgs restricts access to members of these GitHub orgs.
	AllowedOrgs []string `yaml:"allowed_orgs,omitempty"`

	// Tokens configures proxy-issued bearer tokens.
	Tokens auth.TokensConfig `yaml:"tokens"`

	// AccessTokenTTL is the lifetime of proxy-issued access tokens.
	AccessTokenTTL time.Duration `yaml:"access_token_ttl,omitempty"`

	// RefreshTokenTTL is the lifetime of proxy-issued refresh tokens.
	RefreshTokenTTL time.Duration `yaml:"refresh_token_ttl,omitempty"`

	// SuccessPage customizes the OAuth callback success page shown in the browser.
	SuccessPage *auth.SuccessPageConfig `yaml:"success_page,omitempty"`
}

// DatasourceConfig is the interface every datasource config must satisfy.
// The Authorizer uses this to build access rules generically, ensuring that
// any new datasource type added to the proxy must include authorization support.
type DatasourceConfig interface {
	DatasourceName() string
	DatasourceDescription() string
	DatasourceAllowedOrgs() []string
}

// DevnetServicesConfig configures the /devnet relay. Each service is a feature
// of the same name ("spamoor", "assertoor") that allowed_orgs, or a Cedar
// policy on Feature::"<name>", grants. Who may write on a devnet is decided
// by the IdP and the devnet's grants through Identity. With Identity set, the
// relay also returns the caller's own devnet token on POST
// /devnet/token/{label}: the feature Feature::"devnet-token", which only
// authorization.policies grants.
type DevnetServicesConfig struct {
	DomainSuffix string                 `yaml:"domain_suffix,omitempty"`
	Identity     *DevnetIdentityConfig  `yaml:"identity,omitempty"`
	Services     []BaseDatasourceConfig `yaml:"services"`
}

// DevnetIdentityConfig lets the relay act as the caller on devnets: it
// exchanges the caller's token at the IdP (TokenURL, for ClientID) and uses
// the result at the devnet authenticatoor's oidc.bearer endpoint. Without it
// every request is relayed anonymously. See handlers.DevnetIdentityConfig.
type DevnetIdentityConfig struct {
	TokenURL               string   `yaml:"token_url"`
	ClientID               string   `yaml:"client_id"`
	Scopes                 []string `yaml:"scopes,omitempty"`
	AuthenticatoorProvider string   `yaml:"authenticatoor_provider,omitempty"`
}

// BaseDatasourceConfig holds fields common to all datasource configurations.
// Embed this in every datasource config struct to get compile-time enforcement
// of authorization support via the DatasourceConfig interface.
type BaseDatasourceConfig struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description,omitempty"`
	AllowedOrgs []string `yaml:"allowed_orgs,omitempty"`
}

// DatasourceName returns the datasource name.
func (b BaseDatasourceConfig) DatasourceName() string { return b.Name }

// DatasourceDescription returns the datasource description.
func (b BaseDatasourceConfig) DatasourceDescription() string { return b.Description }

// DatasourceAllowedOrgs returns the list of GitHub orgs allowed to access this datasource.
func (b BaseDatasourceConfig) DatasourceAllowedOrgs() []string { return b.AllowedOrgs }

// Compile-time interface checks for datasource configs.
var (
	_ DatasourceConfig = ClickHouseClusterConfig{}
	_ DatasourceConfig = PrometheusInstanceConfig{}
	_ DatasourceConfig = EthNodeInstanceConfig{}
	_ DatasourceConfig = BenchmarkoorInstanceConfig{}
)

// ClickHouseClusterConfig holds ClickHouse cluster configuration.
type ClickHouseClusterConfig struct {
	BaseDatasourceConfig `yaml:",inline"`
	Host                 string                           `yaml:"host"`
	Port                 int                              `yaml:"port"`
	Database             string                           `yaml:"database,omitempty"`
	Username             string                           `yaml:"username"`
	Password             string                           `yaml:"password"`
	Secure               bool                             `yaml:"secure"`
	SkipVerify           bool                             `yaml:"skip_verify,omitempty"`
	Timeout              int                              `yaml:"timeout,omitempty"`
	Autodiscover         bool                             `yaml:"autodiscover,omitempty"`
	AutodiscoverInterval time.Duration                    `yaml:"autodiscover_interval,omitempty"`
	Variants             []ClickHouseClusterVariantConfig `yaml:"variants,omitempty"`
	// Contains declares the datasets stored in this cluster. Passed through to
	// discovery verbatim; the proxy never interprets Params or Notes.
	Contains []DatasetBindingConfig `yaml:"contains,omitempty"`
}

// DatasetBindingConfig declares a dataset stored in a datasource. The dataset
// name matches a knowledge pack in the release; Params are opaque placement
// hints interpreted by that pack (e.g. database: default); Notes says what
// distinguishes this copy from the dataset's other copies — universal query
// knowledge belongs in the dataset pack, cluster-wide behavior in the
// datasource description.
type DatasetBindingConfig struct {
	Dataset string            `yaml:"dataset"`
	Params  map[string]string `yaml:"params,omitempty"`
	Notes   string            `yaml:"notes,omitempty"`
}

func (c DatasetBindingConfig) toBinding() types.DatasetBinding {
	return types.DatasetBinding{Dataset: c.Dataset, Params: c.Params, Notes: c.Notes}
}

func bindingsToInfo(bindings []DatasetBindingConfig) []types.DatasetBinding {
	if len(bindings) == 0 {
		return nil
	}

	out := make([]types.DatasetBinding, 0, len(bindings))
	for _, b := range bindings {
		if b.Dataset == "" {
			continue
		}

		out = append(out, b.toBinding())
	}

	return out
}

// ClickHouseClusterVariantConfig holds one selectable ClickHouse backend.
type ClickHouseClusterVariantConfig struct {
	// Name identifies the variant in authorization policies as
	// Datasource::"<kind>/<datasource>#<name>". Unnamed variants use their
	// index, which changes when variants are reordered.
	Name        string   `yaml:"name,omitempty"`
	AllowedOrgs []string `yaml:"allowed_orgs,omitempty"`
	Host        string   `yaml:"host"`
	Port        int      `yaml:"port"`
	Database    string   `yaml:"database,omitempty"`
	Username    string   `yaml:"username"`
	Password    string   `yaml:"password"`
	Secure      bool     `yaml:"secure"`
	SkipVerify  bool     `yaml:"skip_verify,omitempty"`
	Timeout     int      `yaml:"timeout,omitempty"`
}

// PrometheusInstanceConfig holds Prometheus instance configuration.
type PrometheusInstanceConfig struct {
	BaseDatasourceConfig `yaml:",inline"`
	URL                  string                            `yaml:"url"`
	Username             string                            `yaml:"username,omitempty"`
	Password             string                            `yaml:"password,omitempty"`
	Variants             []PrometheusInstanceVariantConfig `yaml:"variants,omitempty"`
}

// PrometheusInstanceVariantConfig holds one selectable Prometheus backend.
type PrometheusInstanceVariantConfig struct {
	// Name identifies the variant in authorization policies as
	// Datasource::"<kind>/<datasource>#<name>". Unnamed variants use their
	// index, which changes when variants are reordered.
	Name        string   `yaml:"name,omitempty"`
	AllowedOrgs []string `yaml:"allowed_orgs,omitempty"`
	URL         string   `yaml:"url"`
	Username    string   `yaml:"username,omitempty"`
	Password    string   `yaml:"password,omitempty"`
}

// EthNodeInstanceConfig holds Ethereum node API access configuration.
// A single credential pair is used for all beacon and execution node endpoints.
type EthNodeInstanceConfig struct {
	BaseDatasourceConfig `yaml:",inline"`
	Username             string `yaml:"username"`
	Password             string `yaml:"password"`
}

// FaucetInstanceConfig holds the basic-auth credential for the per-network
// agent faucet ingress. Not a datasource — it is never advertised via
// discovery; only the /faucet passthrough uses it.
type FaucetInstanceConfig struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`

	// AllowedOrgs lists the groups allowed to use /faucet. Empty denies every
	// authenticated user; "*" allows all of them. Set it even when the faucet
	// reuses the ethnode credential (username omitted).
	AllowedOrgs []string `yaml:"allowed_orgs,omitempty"`
}

// ToFaucetHandlerConfig returns the credential the faucet passthrough attaches
// upstream: the dedicated faucet block when set, else the ethnode credential.
// Nil disables the /faucet route.
func (c *ServerConfig) ToFaucetHandlerConfig() *handlers.FaucetConfig {
	if c.Faucet != nil && c.Faucet.Username != "" {
		return &handlers.FaucetConfig{Username: c.Faucet.Username, Password: c.Faucet.Password}
	}

	if c.EthNode != nil && c.EthNode.Username != "" {
		return &handlers.FaucetConfig{Username: c.EthNode.Username, Password: c.EthNode.Password}
	}

	return nil
}

// BenchmarkoorInstanceConfig holds benchmarkoor API instance configuration.
// Benchmarkoor is the execution-client benchmarking service; APIKey is a
// read-only benchmarkoor API key (bmk_...) injected as a Bearer token.
type BenchmarkoorInstanceConfig struct {
	BaseDatasourceConfig `yaml:",inline"`
	URL                  string `yaml:"url"`
	APIKey               string `yaml:"api_key,omitempty"`
	// UIURL is the public benchmarkoor web UI, used to build deep links to
	// runs and suites. The UI host is not derivable from the API URL.
	UIURL string `yaml:"ui_url,omitempty"`
}

// RateLimitConfig holds rate limiting configuration.
type RateLimitConfig struct {
	// Enabled controls whether rate limiting is active.
	Enabled bool `yaml:"enabled"`

	// RequestsPerMinute is the maximum requests per minute per user.
	RequestsPerMinute int `yaml:"requests_per_minute,omitempty"`

	// BurstSize is the maximum burst size.
	BurstSize int `yaml:"burst_size,omitempty"`
}

// AuditConfig holds audit logging configuration.
type AuditConfig struct {
	// Enabled controls whether audit logging is active.
	Enabled bool `yaml:"enabled"`
	// LogRequestBody captures the upstream request payload (e.g. the ClickHouse
	// SQL or other POST body) in the audit entry. The full body is always
	// forwarded upstream; only the audited copy is truncated to MaxBodyBytes.
	// Defaults to true when unset.
	LogRequestBody *bool `yaml:"log_request_body"`
	// LogResponseBody captures the upstream response payload in the audit entry.
	// Response bodies can be large (full result sets), so this is off by default;
	// the audited copy is truncated to MaxBodyBytes.
	LogResponseBody bool `yaml:"log_response_body"`
	// MaxBodyBytes caps how many bytes of each captured body are stored in the
	// audit entry. Zero falls back to defaultMaxAuditBodyBytes.
	MaxBodyBytes int `yaml:"max_body_bytes"`
}

// EmbeddingConfig holds configuration for the remote embedding API.
type EmbeddingConfig struct {
	// APIKey is the API key for the embedding provider (e.g., OpenRouter).
	APIKey string `yaml:"api_key"`

	// Model is the embedding model name (default: "openai/text-embedding-3-small"
	// for v1, "google/gemini-embedding-2" for v2/v3).
	Model string `yaml:"model,omitempty"`

	// APIURL is the base URL of the embedding API (default: "https://openrouter.ai/api/v1").
	APIURL string `yaml:"api_url,omitempty"`

	// Dimensions requests a fixed output dimensionality (Matryoshka) from the
	// embedding API. Used by embedding_v2; ignored by the v1 embedding block.
	Dimensions int `yaml:"dimensions,omitempty"`

	// Cache holds embedding cache configuration.
	Cache EmbeddingCacheConfig `yaml:"cache"`
}

// EmbeddingCacheConfig holds cache configuration for embeddings.
type EmbeddingCacheConfig struct {
	// Backend is the cache backend: "memory" (default) or "redis".
	Backend string `yaml:"backend,omitempty"`

	// RedisURL is the Redis connection URL (required when backend is "redis").
	RedisURL string `yaml:"redis_url,omitempty"`
}

// MetricsConfig holds Prometheus metrics configuration for the proxy.
type MetricsConfig struct {
	// Enabled controls whether the Prometheus metrics server is active.
	Enabled bool `yaml:"enabled"`

	// ListenAddr is the address to serve the /metrics endpoint on.
	ListenAddr string `yaml:"listen_addr,omitempty"`

	// Port is the port to serve the /metrics endpoint on (default: 9090).
	Port int `yaml:"port,omitempty"`
}

// ApplyDefaults sets default values for the server config.
func (c *ServerConfig) ApplyDefaults() {
	// Server defaults.
	if c.Server.ListenAddr == "" {
		c.Server.ListenAddr = ":18081"
	}

	if c.Server.ReadTimeout == 0 {
		c.Server.ReadTimeout = 30 * time.Second
	}

	if c.Server.WriteTimeout == 0 {
		c.Server.WriteTimeout = 5 * time.Minute
	}

	if c.Server.IdleTimeout == 0 {
		c.Server.IdleTimeout = 60 * time.Second
	}

	// Auth defaults.
	// Default to no auth for local development. Hosted deployments should explicitly set oauth mode.
	if c.Auth.Mode == "" {
		c.Auth.Mode = AuthModeNone
	}

	if c.Auth.AccessTokenTTL == 0 {
		c.Auth.AccessTokenTTL = 1 * time.Hour
	}

	if c.Auth.RefreshTokenTTL == 0 {
		c.Auth.RefreshTokenTTL = 30 * 24 * time.Hour
	}

	// Rate limiting defaults.
	if c.RateLimiting.RequestsPerMinute == 0 {
		c.RateLimiting.RequestsPerMinute = 60
	}

	if c.RateLimiting.BurstSize == 0 {
		c.RateLimiting.BurstSize = 10
	}

	// Audit defaults. Request body logging is on by default; response body
	// logging is opt-in (zero value false).
	if c.Audit.LogRequestBody == nil {
		enabled := true
		c.Audit.LogRequestBody = &enabled
	}

	// Metrics defaults.
	if c.Metrics.Port == 0 {
		c.Metrics.Port = 9090
	}

	if c.Metrics.ListenAddr == "" {
		c.Metrics.ListenAddr = fmt.Sprintf("127.0.0.1:%d", c.Metrics.Port)
	}

	// Embedding defaults.
	if c.Embedding != nil {
		if c.Embedding.Model == "" {
			c.Embedding.Model = "openai/text-embedding-3-small"
		}

		if c.Embedding.APIURL == "" {
			c.Embedding.APIURL = "https://openrouter.ai/api/v1"
		}

		if c.Embedding.Cache.Backend == "" {
			c.Embedding.Cache.Backend = "memory"
		}
	}

	// Embedding v2/v3 defaults.
	if c.EmbeddingV2 != nil {
		if c.EmbeddingV2.Model == "" {
			c.EmbeddingV2.Model = "google/gemini-embedding-2"
		}

		if c.EmbeddingV2.APIURL == "" {
			c.EmbeddingV2.APIURL = "https://openrouter.ai/api/v1"
		}

		if c.EmbeddingV2.Dimensions == 0 {
			c.EmbeddingV2.Dimensions = 1536
		}

		if c.EmbeddingV2.Cache.Backend == "" {
			c.EmbeddingV2.Cache.Backend = "memory"
		}
	}

	// ClickHouse defaults.
	for i := range c.ClickHouse {
		if len(c.ClickHouse[i].Variants) > 0 {
			for j := range c.ClickHouse[i].Variants {
				if c.ClickHouse[i].Variants[j].Port == 0 {
					c.ClickHouse[i].Variants[j].Port = defaultClickHousePort(c.ClickHouse[i].Variants[j].Secure)
				}
			}

			continue
		}

		if c.ClickHouse[i].Port == 0 {
			c.ClickHouse[i].Port = defaultClickHousePort(c.ClickHouse[i].Secure)
		}

		if c.ClickHouse[i].Autodiscover && c.ClickHouse[i].AutodiscoverInterval == 0 {
			c.ClickHouse[i].AutodiscoverInterval = defaultAutodiscoverInterval
		}
	}
}

// Validate validates the server config.
func (c *ServerConfig) Validate() error {
	if c.Auth.Mode == AuthModeOAuth {
		if c.Auth.GitHub == nil {
			return fmt.Errorf("auth.github is required when auth.mode is 'oauth'")
		}

		if c.Auth.GitHub.ClientID == "" {
			return fmt.Errorf("auth.github.client_id is required")
		}

		if c.Auth.GitHub.ClientSecret == "" {
			return fmt.Errorf("auth.github.client_secret is required")
		}

		if c.Auth.Tokens.SecretKey == "" {
			return fmt.Errorf("auth.tokens.secret_key is required")
		}

		if strings.TrimSpace(c.Auth.IssuerURL) == "" {
			return fmt.Errorf("auth.issuer_url is required")
		}
	}

	if c.Auth.Mode == AuthModeOIDC {
		if len(c.Auth.Issuers) == 0 {
			return fmt.Errorf("auth.issuers must contain at least one issuer when auth.mode is 'oidc'")
		}

		for i, issuer := range c.Auth.Issuers {
			if strings.TrimSpace(issuer.IssuerURL) == "" {
				return fmt.Errorf("auth.issuers[%d].issuer_url is required", i)
			}

			if strings.TrimSpace(issuer.ClientID) == "" {
				return fmt.Errorf("auth.issuers[%d].client_id is required", i)
			}
		}
	}

	// Validate embedding config.
	if c.Embedding != nil {
		if c.Embedding.APIKey == "" {
			return fmt.Errorf("embedding.api_key is required when embedding is configured")
		}

		if c.Embedding.Cache.Backend == "redis" && c.Embedding.Cache.RedisURL == "" {
			return fmt.Errorf("embedding.cache.redis_url is required when cache backend is 'redis'")
		}
	}

	// Validate embedding v2/v3 config.
	if c.EmbeddingV2 != nil {
		if c.EmbeddingV2.APIKey == "" {
			return fmt.Errorf("embedding_v2.api_key is required when embedding_v2 is configured")
		}

		// Dimensions is embedding-space identity; a non-positive value would
		// start cleanly, advertise a bad space, then fail every embed request.
		if c.EmbeddingV2.Dimensions < 1 {
			return fmt.Errorf("embedding_v2.dimensions must be positive, got %d", c.EmbeddingV2.Dimensions)
		}

		if c.EmbeddingV2.Cache.Backend == "redis" && c.EmbeddingV2.Cache.RedisURL == "" {
			return fmt.Errorf("embedding_v2.cache.redis_url is required when cache backend is 'redis'")
		}
	}

	if c.GitHub != nil && c.GitHub.App.IsSet() {
		if _, err := c.GitHub.App.ToHandlerConfig(); err != nil {
			return err
		}
	}

	if _, err := c.GitHub.ToWorkflows(); err != nil {
		return err
	}

	if c.GitHub != nil && len(c.GitHub.Workflows) > 0 && (c.Auth.Mode == AuthModeNone || c.Auth.Mode == "") {
		return fmt.Errorf("github.workflows requires authentication: with auth mode none anyone who can reach the proxy could dispatch them")
	}

	if _, err := ParsePolicies(c.Authorization.Policies); err != nil {
		return fmt.Errorf("authorization.policies: %w", err)
	}

	entries := make([]access.Entry, 0, len(c.Access))
	for _, entry := range c.Access {
		entries = append(entries, entry.Entry)
	}

	if err := access.Validate(entries); err != nil {
		return err
	}

	for i, entry := range c.Access {
		if entry.SubjectTokenCommand != "" {
			return fmt.Errorf("access[%d].subject_token_command is local only: clients never run a command the proxy serves", i)
		}
	}

	// Validate at least one datasource is configured.
	if len(c.ClickHouse) == 0 && len(c.Prometheus) == 0 && c.EthNode == nil && len(c.Benchmarkoor) == 0 &&
		c.DevnetServices == nil {
		return fmt.Errorf("at least one datasource (clickhouse, prometheus, ethnode, benchmarkoor, or devnet_services) must be configured")
	}

	if err := c.DevnetServices.validate(); err != nil {
		return err
	}

	// Validate ClickHouse configs.
	for i, ch := range c.ClickHouse {
		if ch.Name == "" {
			return fmt.Errorf("clickhouse[%d].name is required", i)
		}

		for j, b := range ch.Contains {
			if b.Dataset == "" {
				return fmt.Errorf("clickhouse[%d].contains[%d].dataset is required", i, j)
			}
		}

		if ch.AutodiscoverInterval < 0 {
			return fmt.Errorf("clickhouse[%d].autodiscover_interval cannot be negative", i)
		}

		if len(ch.Variants) > 0 {
			if ch.Autodiscover {
				return fmt.Errorf("clickhouse[%d] %q cannot use autodiscover with variants", i, ch.Name)
			}

			if len(ch.AllowedOrgs) > 0 {
				return fmt.Errorf("clickhouse[%d] %q cannot set top-level allowed_orgs with variants", i, ch.Name)
			}

			if ch.Host != "" || ch.Port != 0 || ch.Database != "" ||
				ch.Username != "" || ch.Password != "" || ch.Secure || ch.SkipVerify || ch.Timeout != 0 {
				return fmt.Errorf("clickhouse[%d] %q cannot mix top-level backend fields with variants", i, ch.Name)
			}

			names := make([]string, 0, len(ch.Variants))
			for j, variant := range ch.Variants {
				if variant.Host == "" {
					return fmt.Errorf("clickhouse[%d].variants[%d].host is required", i, j)
				}

				names = append(names, variant.Name)
			}

			if err := validateVariantNames(fmt.Sprintf("clickhouse[%d]", i), names); err != nil {
				return err
			}

			continue
		}

		if ch.Host == "" {
			return fmt.Errorf("clickhouse[%d].host is required", i)
		}

		if ch.Autodiscover && strings.TrimSpace(ch.Database) == "" {
			return fmt.Errorf("clickhouse[%d].database is required when autodiscover is enabled", i)
		}
	}

	// Validate Prometheus configs.
	for i, prom := range c.Prometheus {
		if prom.Name == "" {
			return fmt.Errorf("prometheus[%d].name is required", i)
		}

		if len(prom.Variants) > 0 {
			if len(prom.AllowedOrgs) > 0 {
				return fmt.Errorf("prometheus[%d] %q cannot set top-level allowed_orgs with variants", i, prom.Name)
			}

			if prom.URL != "" || prom.Username != "" || prom.Password != "" {
				return fmt.Errorf("prometheus[%d] %q cannot mix top-level backend fields with variants", i, prom.Name)
			}

			names := make([]string, 0, len(prom.Variants))
			for j, variant := range prom.Variants {
				if variant.URL == "" {
					return fmt.Errorf("prometheus[%d].variants[%d].url is required", i, j)
				}

				names = append(names, variant.Name)
			}

			if err := validateVariantNames(fmt.Sprintf("prometheus[%d]", i), names); err != nil {
				return err
			}

			continue
		}

		if prom.URL == "" {
			return fmt.Errorf("prometheus[%d].url is required", i)
		}
	}

	// Validate benchmarkoor configs.
	for i, bench := range c.Benchmarkoor {
		if bench.Name == "" {
			return fmt.Errorf("benchmarkoor[%d].name is required", i)
		}

		if bench.URL == "" {
			return fmt.Errorf("benchmarkoor[%d].url is required", i)
		}
	}

	return nil
}

// devnetDomainSuffix matches a DNS zone such as "ethpandaops.io".
var devnetDomainSuffix = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)

// devnetProviderName matches an authenticatoor provider instance name.
var devnetProviderName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func (d *DevnetServicesConfig) validate() error {
	if d == nil {
		return nil
	}

	if d.DomainSuffix != "" && !devnetDomainSuffix.MatchString(d.DomainSuffix) {
		return fmt.Errorf("devnet_services.domain_suffix %q is not a DNS zone", d.DomainSuffix)
	}

	if err := d.Identity.validate(); err != nil {
		return err
	}

	if len(d.Services) == 0 {
		return fmt.Errorf("devnet_services.services must list at least one of %v", handlers.DevnetServiceNames)
	}

	seen := make(map[string]struct{}, len(d.Services))
	for i, svc := range d.Services {
		if !slices.Contains(handlers.DevnetServiceNames, svc.Name) {
			return fmt.Errorf("devnet_services.services[%d].name %q is not one of %v", i, svc.Name, handlers.DevnetServiceNames)
		}

		if _, dup := seen[svc.Name]; dup {
			return fmt.Errorf("devnet_services.services[%d].name %q is duplicated", i, svc.Name)
		}

		seen[svc.Name] = struct{}{}
	}

	return nil
}

func (i *DevnetIdentityConfig) validate() error {
	if i == nil {
		return nil
	}

	u, err := url.Parse(i.TokenURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("devnet_services.identity.token_url %q must be an absolute http(s) URL", i.TokenURL)
	}

	if strings.TrimSpace(i.ClientID) == "" {
		return fmt.Errorf("devnet_services.identity.client_id is required")
	}

	if i.AuthenticatoorProvider != "" && !devnetProviderName.MatchString(i.AuthenticatoorProvider) {
		return fmt.Errorf("devnet_services.identity.authenticatoor_provider %q must match %s",
			i.AuthenticatoorProvider, devnetProviderName.String())
	}

	return nil
}

// ToDevnetHandlerConfig converts the devnet_services block to the handler
// config, or nil when the relay is not configured.
func (c *ServerConfig) ToDevnetHandlerConfig() *handlers.DevnetConfig {
	if c.DevnetServices == nil {
		return nil
	}

	names := make([]string, 0, len(c.DevnetServices.Services))
	for _, svc := range c.DevnetServices.Services {
		names = append(names, svc.Name)
	}

	cfg := &handlers.DevnetConfig{
		Services:     names,
		DomainSuffix: c.DevnetServices.DomainSuffix,
	}

	if id := c.DevnetServices.Identity; id != nil {
		cfg.Identity = &handlers.DevnetIdentityConfig{
			TokenURL:               id.TokenURL,
			ClientID:               id.ClientID,
			Scopes:                 id.Scopes,
			AuthenticatoorProvider: id.AuthenticatoorProvider,
		}
	}

	return cfg
}

// ToBenchmarkoorHandlerConfigs converts the benchmarkoor instance configs to
// handler configs.
func (c *ServerConfig) ToBenchmarkoorHandlerConfigs() []handlers.BenchmarkoorConfig {
	if len(c.Benchmarkoor) == 0 {
		return nil
	}

	configs := make([]handlers.BenchmarkoorConfig, 0, len(c.Benchmarkoor))
	for _, bench := range c.Benchmarkoor {
		configs = append(configs, handlers.BenchmarkoorConfig{
			Name:        bench.Name,
			Description: bench.Description,
			URL:         bench.URL,
			APIKey:      bench.APIKey,
		})
	}

	return configs
}

// ToHandlerConfigs converts the server config to handler configs.
func (c *ServerConfig) ToHandlerConfigs() ([]handlers.ClickHouseConfig, []handlers.PrometheusConfig, *handlers.EthNodeConfig) {
	// Convert ClickHouse configs.
	chConfigs := make([]handlers.ClickHouseConfig, 0, len(c.ClickHouse))
	for _, ch := range c.ClickHouse {
		if ch.Autodiscover {
			continue
		}

		if len(ch.Variants) > 0 {
			for i, variant := range ch.Variants {
				chConfigs = append(chConfigs, handlers.ClickHouseConfig{
					Name:        ch.Name,
					RouteName:   datasourceVariantRouteName(ch.Name, i),
					Description: ch.Description,
					Host:        variant.Host,
					Port:        variant.Port,
					Database:    variant.Database,
					Username:    variant.Username,
					Password:    variant.Password,
					Secure:      variant.Secure,
					SkipVerify:  variant.SkipVerify,
					Timeout:     variant.Timeout,
				})
			}

			continue
		}

		chConfigs = append(chConfigs, handlers.ClickHouseConfig{
			Name:        ch.Name,
			Description: ch.Description,
			Host:        ch.Host,
			Port:        ch.Port,
			Database:    ch.Database,
			Username:    ch.Username,
			Password:    ch.Password,
			Secure:      ch.Secure,
			SkipVerify:  ch.SkipVerify,
			Timeout:     ch.Timeout,
		})
	}

	// Convert Prometheus configs.
	promConfigs := make([]handlers.PrometheusConfig, 0, len(c.Prometheus))
	for _, prom := range c.Prometheus {
		if len(prom.Variants) > 0 {
			for i, variant := range prom.Variants {
				promConfigs = append(promConfigs, handlers.PrometheusConfig{
					Name:        prom.Name,
					RouteName:   datasourceVariantRouteName(prom.Name, i),
					Description: prom.Description,
					URL:         variant.URL,
					Username:    variant.Username,
					Password:    variant.Password,
				})
			}

			continue
		}

		promConfigs = append(promConfigs, handlers.PrometheusConfig{
			Name:        prom.Name,
			Description: prom.Description,
			URL:         prom.URL,
			Username:    prom.Username,
			Password:    prom.Password,
		})
	}

	// Convert EthNode config.
	var ethNodeConfig *handlers.EthNodeConfig
	if c.EthNode != nil && c.EthNode.Username != "" {
		ethNodeConfig = &handlers.EthNodeConfig{
			Username: c.EthNode.Username,
			Password: c.EthNode.Password,
		}
	}

	return chConfigs, promConfigs, ethNodeConfig
}

func defaultClickHousePort(secure bool) int {
	if secure {
		return 8443
	}

	return 8123
}

var variantNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

func validateVariantNames(field string, names []string) error {
	seen := make(map[string]struct{}, len(names))

	for j, name := range names {
		if name == "" {
			continue
		}

		if !variantNamePattern.MatchString(name) {
			return fmt.Errorf("%s.variants[%d].name %q must match %s", field, j, name, variantNamePattern)
		}

		if _, dup := seen[name]; dup {
			return fmt.Errorf("%s.variants[%d].name %q is not unique", field, j, name)
		}

		seen[name] = struct{}{}
	}

	return nil
}

func datasourceVariantRouteName(name string, index int) string {
	return fmt.Sprintf("%s\x00variant\x00%d", name, index)
}

func metadataValue(key, value string) map[string]string {
	if value == "" {
		return nil
	}

	return map[string]string{key: value}
}

// envVarWithDefaultPattern matches ${VAR_NAME:-default} patterns.
var envVarWithDefaultPattern = regexp.MustCompile(`\$\{([^}:]+)(?::-([^}]*))?\}`)

// LoadServerConfig loads a proxy server config from a YAML file.
func LoadServerConfig(path string) (*ServerConfig, error) {
	resolvedPath, err := configpath.ResolveProxyConfigPath(path, "")
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(resolvedPath)
	if err != nil {
		return nil, fmt.Errorf("reading config file %s: %w", resolvedPath, err)
	}

	// Substitute environment variables.
	substituted, err := substituteEnvVars(string(data))
	if err != nil {
		return nil, fmt.Errorf("substituting env vars: %w", err)
	}

	var cfg ServerConfig
	if err := yaml.Unmarshal([]byte(substituted), &cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	cfg.ApplyDefaults()

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validating config: %w", err)
	}

	return &cfg, nil
}

// substituteEnvVars replaces ${VAR_NAME} and ${VAR_NAME:-default} patterns with environment variable values.
// Lines that are comments (starting with #) are skipped.
// Missing environment variables without defaults are replaced with empty strings (lenient mode).
func substituteEnvVars(content string) (string, error) {
	lines := strings.Split(content, "\n")

	for i, line := range lines {
		// Skip lines that are YAML comments.
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}

		lines[i] = envVarWithDefaultPattern.ReplaceAllStringFunc(line, func(match string) string {
			parts := envVarWithDefaultPattern.FindStringSubmatch(match)
			varName := parts[1]
			defaultVal := ""
			if len(parts) > 2 {
				defaultVal = parts[2]
			}

			value := os.Getenv(varName)
			if value == "" {
				return defaultVal // Use default or empty string
			}

			return value
		})
	}

	return strings.Join(lines, "\n"), nil
}
