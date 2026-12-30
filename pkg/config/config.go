package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/configpath"
)

const (
	defaultServerPort                   = 2480
	defaultProxyName                    = "primary"
	defaultProxyURL                     = "http://localhost:18081"
	defaultLocalProxyClickHouseName     = "local-kurtosis"
	defaultLocalProxyClickHouseDesc     = "Local Kurtosis devnet logs (OpenTelemetry, autodiscovered)"
	defaultLocalProxyClickHouseHost     = "host.docker.internal"
	defaultLocalProxyClickHousePort     = 18123
	defaultLocalProxyClickHouseDatabase = "otel"
	defaultLocalProxyClickHouseInterval = 10 * time.Second
)

type Config struct {
	Server         ServerConfig         `yaml:"server"`
	Sandbox        yaml.Node            `yaml:"sandbox,omitempty"`
	Proxy          ProxyConfig          `yaml:"proxy"`
	Proxies        []ProxyConfig        `yaml:"proxies,omitempty"`
	LocalProxy     LocalProxyConfig     `yaml:"local_proxy,omitempty"`
	Storage        StorageConfig        `yaml:"storage"`
	Observability  ObservabilityConfig  `yaml:"observability"`
	ConsensusSpecs ConsensusSpecsConfig `yaml:"consensus_specs,omitempty"`
	Hosted         yaml.Node            `yaml:"hosted,omitempty"`
	Access         []access.Entry       `yaml:"access,omitempty"`

	path string `yaml:"-"`
}

type ConsensusSpecsConfig struct {
	// Repository is the GitHub owner/repo (e.g. "ethereum/consensus-specs").
	// Defaults to "ethereum/consensus-specs".
	Repository string `yaml:"repository,omitempty"`

	// Ref is the git ref (branch, tag, or SHA) to fetch.
	// When empty, the latest GitHub release tag is used.
	Ref string `yaml:"ref,omitempty"`
}

type StorageConfig struct {
	BaseDir string `yaml:"base_dir,omitempty"`

	// CacheDir is the directory for the local embedding vector cache.
	// Defaults to ~/.panda/data/cache.
	CacheDir string `yaml:"cache_dir,omitempty"`
}

type ServerConfig struct {
	Host    string `yaml:"host"`
	Port    int    `yaml:"port"`
	BaseURL string `yaml:"base_url"`
	URL     string `yaml:"url,omitempty"`

	// AllowedHosts are host names, besides localhost and base_url's host, that
	// a local server answers requests for. Requests by IP address are always
	// answered.
	AllowedHosts []string `yaml:"allowed_hosts,omitempty"`

	// OperatorAddress is a loopback IP and port, such as 127.0.0.1:2481, where a
	// server whose own listener is public also answers its operator without
	// credentials.
	OperatorAddress string `yaml:"operator_address,omitempty"`

	// SandboxURL is ignored; kept so existing configs still parse.
	SandboxURL string `yaml:"sandbox_url,omitempty"`

	Uploads *bool `yaml:"uploads,omitempty"`

	Limits ServerLimits `yaml:"limits,omitempty"`

	// Deprecated: Transport is accepted for backwards compatibility but ignored.
	// The server always runs HTTP with both SSE and streamable-http transports.
	Transport string `yaml:"transport,omitempty"`
}

// ServerLimits bounds what one call returns to an agent.
type ServerLimits struct {
	// MCPResultBytes is the longest result an MCP tool returns. A longer one is
	// cut after a whole row or item.
	MCPResultBytes int `yaml:"mcp_result_bytes,omitempty"`

	// ResponseBytes is the largest result the server reads for an agent of
	// hosted panda, and the largest MCP resource it serves. A larger one fails.
	ResponseBytes int `yaml:"response_bytes,omitempty"`
}

func (c ServerConfig) UploadsEnabled() bool {
	return c.Uploads == nil || *c.Uploads
}

type ObservabilityConfig struct {
	MetricsEnabled bool   `yaml:"metrics_enabled"`
	MetricsPort    int    `yaml:"metrics_port"`
	MetricsAddr    string `yaml:"metrics_addr,omitempty"`
}

type ProxyConfig struct {
	Name string `yaml:"name,omitempty"`

	URL string `yaml:"url"`

	// Auth configures authentication for the proxy.
	// Optional - if not set, the proxy must allow unauthenticated access.
	Auth *ProxyAuthConfig `yaml:"auth,omitempty"`

	DelegationAudience string `yaml:"delegation_audience,omitempty"`
}

type ProxyAuthConfig struct {
	Mode string `yaml:"mode,omitempty"`

	IssuerURL string `yaml:"issuer_url"`

	ClientID string `yaml:"client_id"`

	Username string `yaml:"username,omitempty"`

	Password string `yaml:"password,omitempty"`

	Resource string `yaml:"resource,omitempty"`

	Scopes []string `yaml:"scopes,omitempty"`

	RefreshTokenTTL time.Duration `yaml:"refresh_token_ttl,omitempty"`
}

func (p ProxyConfig) ResolvedAuthIssuerURL() string {
	if p.Auth == nil {
		return ""
	}

	issuer := strings.TrimSpace(p.Auth.IssuerURL)
	if issuer == "" {
		issuer = p.URL
	}

	return strings.TrimRight(strings.TrimSpace(issuer), "/")
}

// ResolvedAuthResource returns the RFC 8707 resource used for this proxy's auth,
// applying the same defaulting the credential store keys on: empty for external
// issuers (oidc, client_credentials), and the proxy URL for the legacy embedded
// oauth issuer. Kept in lockstep with ResolvedAuthIssuerURL so credential paths
// never diverge between the proxy client and the server's auth controller.
func (p ProxyConfig) ResolvedAuthResource() string {
	if p.Auth == nil {
		return ""
	}

	resource := strings.TrimSpace(p.Auth.Resource)

	mode := strings.TrimSpace(p.Auth.Mode)
	if resource == "" && mode != "oidc" && mode != "client_credentials" {
		resource = p.URL
	}

	return strings.TrimRight(strings.TrimSpace(resource), "/")
}

type LocalProxyConfig struct {
	// Enabled controls whether the server starts an in-process local proxy.
	// Defaults to true.
	Enabled *bool `yaml:"enabled,omitempty"`

	ClickHouse []LocalProxyClickHouseConfig `yaml:"clickhouse,omitempty"`
}

func (c *LocalProxyConfig) IsEnabled() bool {
	if c.Enabled == nil {
		return true
	}

	return *c.Enabled
}

type LocalProxyClickHouseConfig struct {
	Name                 string                     `yaml:"name"`
	Description          string                     `yaml:"description,omitempty"`
	Host                 string                     `yaml:"host"`
	Port                 int                        `yaml:"port"`
	Database             string                     `yaml:"database,omitempty"`
	Username             string                     `yaml:"username,omitempty"`
	Password             string                     `yaml:"password,omitempty"`
	Secure               bool                       `yaml:"secure,omitempty"`
	Autodiscover         bool                       `yaml:"autodiscover,omitempty"`
	AutodiscoverInterval time.Duration              `yaml:"autodiscover_interval,omitempty"`
	Contains             []LocalProxyDatasetBinding `yaml:"contains,omitempty"`
}

type LocalProxyDatasetBinding struct {
	Dataset string            `yaml:"dataset"`
	Params  map[string]string `yaml:"params,omitempty"`
	Notes   string            `yaml:"notes,omitempty"`
}

func Load(path string) (*Config, error) {
	resolvedPath, err := configpath.ResolveAppConfigPath(path)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(resolvedPath)
	if err != nil {
		return nil, fmt.Errorf("reading config file %s: %w", resolvedPath, err)
	}

	substituted, err := substituteEnvVars(string(data))
	if err != nil {
		return nil, fmt.Errorf("substituting env vars: %w", err)
	}

	var cfg Config
	decoder := yaml.NewDecoder(bytes.NewReader([]byte(substituted)))
	decoder.KnownFields(true)

	if err := decoder.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	if err := rejectSingularAndPluralProxies(cfg.Proxy, cfg.Proxies); err != nil {
		return nil, err
	}

	applyDefaults(&cfg)

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validating config: %w", err)
	}

	cfg.path = resolvedPath

	return &cfg, nil
}

func BaseUsesProxyList(path string) (bool, error) {
	resolvedPath, err := configpath.ResolveAppConfigPath(path)
	if err != nil {
		return false, err
	}

	data, err := os.ReadFile(resolvedPath)
	if err != nil {
		return false, fmt.Errorf("reading config file %s: %w", resolvedPath, err)
	}

	substituted, err := substituteEnvVars(string(data))
	if err != nil {
		return false, fmt.Errorf("substituting env vars: %w", err)
	}

	var raw map[string]any
	if err := yaml.Unmarshal([]byte(substituted), &raw); err != nil {
		return false, fmt.Errorf("parsing config: %w", err)
	}

	proxies, ok := raw["proxies"].([]any)
	return ok && len(proxies) > 0, nil
}

// DecodeSection decodes a section of the config that another package owns
// into v, refusing keys v does not have.
func DecodeSection(section *yaml.Node, v any) error {
	data, err := yaml.Marshal(section)
	if err != nil {
		return err
	}

	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)

	return decoder.Decode(v)
}

func (c *Config) Path() string {
	return c.path
}

func (c *Config) IgnoredKeys() []string {
	var keys []string

	if !c.Sandbox.IsZero() {
		keys = append(keys, "sandbox")
	}

	if c.Server.SandboxURL != "" {
		keys = append(keys, "server.sandbox_url")
	}

	if c.Storage.BaseDir != "" {
		keys = append(keys, "storage.base_dir")
	}

	return keys
}

var envVarWithDefaultPattern = regexp.MustCompile(`\$\{([^}:]+)(?::-([^}]*))?\}`)

func substituteEnvVars(content string) (string, error) {
	lines := strings.Split(content, "\n")

	for i, line := range lines {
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
				return defaultVal
			}

			return value
		})
	}

	return strings.Join(lines, "\n"), nil
}

// DefaultServerHostEnv supplies the listen host when server.host is unset.
const DefaultServerHostEnv = "PANDA_SERVER_DEFAULT_HOST"

func applyDefaults(cfg *Config) {
	if cfg.Server.Host == "" {
		cfg.Server.Host = cmp.Or(strings.TrimSpace(os.Getenv(DefaultServerHostEnv)), "127.0.0.1")
	}

	if cfg.Server.Port == 0 {
		cfg.Server.Port = defaultServerPort
	}

	if cfg.Server.Limits.MCPResultBytes == 0 {
		cfg.Server.Limits.MCPResultBytes = 60_000
	}

	if cfg.Server.Limits.ResponseBytes == 0 {
		cfg.Server.Limits.ResponseBytes = 4 << 20
	}

	if cfg.Observability.MetricsPort == 0 {
		cfg.Observability.MetricsPort = 2490
	}

	if cfg.Observability.MetricsAddr == "" {
		cfg.Observability.MetricsAddr = net.JoinHostPort(cfg.Server.Host, strconv.Itoa(cfg.Observability.MetricsPort))
	}

	normalizeProxyConfigs(&cfg.Proxy, &cfg.Proxies, defaultProxyURL)

	applyLocalProxyDefaults(&cfg.LocalProxy)

	if cfg.ConsensusSpecs.Repository == "" {
		cfg.ConsensusSpecs.Repository = "ethereum/consensus-specs"
	}

	if cfg.Storage.CacheDir == "" {
		cfg.Storage.CacheDir = pandaDataDir("cache")
	}
}

func normalizeProxyConfigs(primary *ProxyConfig, proxies *[]ProxyConfig, defaultURL string) {
	if len(*proxies) > 0 {
		normalizeProxyList(*proxies)
		*primary = (*proxies)[0]

		return
	}

	if *proxies != nil && !primary.isConfigured() {
		return
	}

	if !primary.isConfigured() && defaultURL == "" {
		return
	}

	if strings.TrimSpace(primary.Name) == "" {
		primary.Name = defaultProxyName
	}

	if strings.TrimSpace(primary.URL) == "" {
		primary.URL = defaultURL
	}

	primary.URL = strings.TrimRight(strings.TrimSpace(primary.URL), "/")
	*proxies = []ProxyConfig{*primary}
}

func rejectSingularAndPluralProxies(primary ProxyConfig, proxies []ProxyConfig) error {
	if primary.isConfigured() && len(proxies) > 0 {
		return fmt.Errorf(`cannot set both "proxy" and "proxies"; use one or the other`)
	}

	return nil
}

func normalizeProxyList(proxies []ProxyConfig) {
	for i := range proxies {
		if strings.TrimSpace(proxies[i].Name) == "" {
			proxies[i].Name = defaultProxyName
			if i > 0 {
				proxies[i].Name = fmt.Sprintf("proxy-%d", i+1)
			}
		}

		proxies[i].URL = strings.TrimRight(strings.TrimSpace(proxies[i].URL), "/")
	}
}

func (c ProxyConfig) isConfigured() bool {
	return strings.TrimSpace(c.Name) != "" ||
		strings.TrimSpace(c.URL) != "" ||
		c.Auth != nil
}

func applyLocalProxyDefaults(cfg *LocalProxyConfig) {
	if cfg.Enabled == nil {
		enabled := true
		cfg.Enabled = &enabled
	}

	if len(cfg.ClickHouse) == 0 {
		cfg.ClickHouse = []LocalProxyClickHouseConfig{defaultLocalProxyClickHouseConfig()}

		return
	}

	for i := range cfg.ClickHouse {
		applyLocalProxyClickHouseDefaults(&cfg.ClickHouse[i])
	}
}

func defaultLocalProxyClickHouseConfig() LocalProxyClickHouseConfig {
	return LocalProxyClickHouseConfig{
		Name:                 defaultLocalProxyClickHouseName,
		Description:          defaultLocalProxyClickHouseDesc,
		Host:                 defaultLocalProxyClickHouseHost,
		Port:                 defaultLocalProxyClickHousePort,
		Database:             defaultLocalProxyClickHouseDatabase,
		Autodiscover:         true,
		AutodiscoverInterval: defaultLocalProxyClickHouseInterval,
		Contains: []LocalProxyDatasetBinding{
			{
				Dataset: "otel-logs",
				Params:  map[string]string{"database": defaultLocalProxyClickHouseDatabase},
			},
		},
	}
}

func applyLocalProxyClickHouseDefaults(cfg *LocalProxyClickHouseConfig) {
	if cfg.Autodiscover && cfg.AutodiscoverInterval == 0 {
		cfg.AutodiscoverInterval = defaultLocalProxyClickHouseInterval
	}

	cfg.Name = strings.TrimSpace(cfg.Name)
	cfg.Description = strings.TrimSpace(cfg.Description)
	cfg.Host = strings.TrimSpace(cfg.Host)
	cfg.Database = strings.TrimSpace(cfg.Database)
}

func pandaDataDir(subdir string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", ".panda", "data", subdir)
	}

	return filepath.Join(home, ".panda", "data", subdir)
}

func (c *Config) Validate() error {
	if c.Server.Limits.MCPResultBytes < 0 || c.Server.Limits.ResponseBytes < 0 {
		return errors.New("server.limits cannot be negative")
	}

	seenProxyNames := make(map[string]struct{}, len(c.Proxies))
	for i, proxy := range c.Proxies {
		if strings.TrimSpace(proxy.Name) == "" {
			return fmt.Errorf("proxies[%d].name is required", i)
		}

		if strings.TrimSpace(proxy.URL) == "" {
			return fmt.Errorf("proxies[%d].url is required", i)
		}

		if _, exists := seenProxyNames[proxy.Name]; exists {
			return fmt.Errorf("proxies[%d].name duplicates %q", i, proxy.Name)
		}

		seenProxyNames[proxy.Name] = struct{}{}

		if proxy.Auth != nil && strings.TrimSpace(proxy.Auth.Mode) == "client_credentials" {
			if strings.TrimSpace(proxy.Auth.IssuerURL) == "" {
				return fmt.Errorf("proxies[%d].auth.issuer_url is required for mode client_credentials", i)
			}

			if strings.TrimSpace(proxy.Auth.ClientID) == "" {
				return fmt.Errorf("proxies[%d].auth.client_id is required for mode client_credentials", i)
			}

			if strings.TrimSpace(proxy.Auth.Username) == "" {
				return fmt.Errorf("proxies[%d].auth.username is required for mode client_credentials", i)
			}

			if strings.TrimSpace(proxy.Auth.Password) == "" {
				return fmt.Errorf("proxies[%d].auth.password is required for mode client_credentials", i)
			}
		}
	}

	for i, clickhouse := range c.LocalProxy.ClickHouse {
		if strings.TrimSpace(clickhouse.Name) == "" {
			return fmt.Errorf("local_proxy.clickhouse[%d].name is required", i)
		}

		if strings.TrimSpace(clickhouse.Host) == "" {
			return fmt.Errorf("local_proxy.clickhouse[%d].host is required", i)
		}

		if strings.TrimSpace(clickhouse.Database) == "" {
			return fmt.Errorf("local_proxy.clickhouse[%d].database is required", i)
		}

		if clickhouse.AutodiscoverInterval < 0 {
			return fmt.Errorf("local_proxy.clickhouse[%d].autodiscover_interval cannot be negative", i)
		}
	}

	return nil
}
