package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadPromotesSingularProxyToProxies(t *testing.T) {
	t.Parallel()

	path := writeConfig(t, `
server:
  base_url: "http://localhost:2480"
proxy:
  url: "http://hosted.example:18081/"
  auth:
    mode: "oidc"
    issuer_url: "https://issuer.example"
    client_id: "panda"
`)

	cfg, err := Load(path)
	require.NoError(t, err)

	require.Len(t, cfg.Proxies, 1)
	assert.Equal(t, "primary", cfg.Proxies[0].Name)
	assert.Equal(t, "http://hosted.example:18081", cfg.Proxies[0].URL)
	require.NotNil(t, cfg.Proxies[0].Auth)
	assert.Equal(t, "https://issuer.example", cfg.Proxies[0].Auth.IssuerURL)

	assert.Equal(t, cfg.Proxies[0], cfg.Proxy)
}

func TestLoadProxiesListSetsPrimaryCompatibilityProxy(t *testing.T) {
	t.Parallel()

	path := writeConfig(t, `
server:
  base_url: "http://localhost:2480"
proxies:
  - name: hosted
    url: "https://proxy.example/"
    auth:
      mode: "oidc"
      issuer_url: "https://issuer.example"
      client_id: "panda"
  - name: lab
    url: "http://lab.example:18081"
`)

	cfg, err := Load(path)
	require.NoError(t, err)

	require.Len(t, cfg.Proxies, 2)
	assert.Equal(t, "hosted", cfg.Proxies[0].Name)
	assert.Equal(t, "https://proxy.example", cfg.Proxies[0].URL)
	assert.Equal(t, "lab", cfg.Proxies[1].Name)
	assert.Equal(t, "http://lab.example:18081", cfg.Proxies[1].URL)
	assert.Equal(t, cfg.Proxies[0], cfg.Proxy)
}

func TestLoadRejectsSingularAndPluralProxyConfig(t *testing.T) {
	t.Parallel()

	path := writeConfig(t, `
server:
  base_url: "http://localhost:2480"
proxy:
  url: "http://hosted.example:18081"
proxies:
  - name: hosted
    url: "https://proxy.example"
`)

	_, err := Load(path)
	require.Error(t, err)
}

func TestLoadClientReadsAnEmptyFileAsDefaults(t *testing.T) {
	t.Parallel()

	for name, content := range map[string]string{
		"empty":         "",
		"comments only": "# nothing here yet\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cfg, err := LoadClient(writeConfig(t, content))
			require.NoError(t, err)
			assert.Equal(t, "http://localhost:2480", cfg.ServerURL())
		})
	}
}

func TestLoadClientSubstitutesEnvVarsOnlyInAConfigTheUserNamed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")

	for _, name := range []string{"PANDA_CONFIG", "ETHPANDAOPS_CONFIG", "CONFIG_PATH"} {
		t.Setenv(name, "")
	}

	t.Setenv("PANDA_TEST_SECRET", "s3cr3t")

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("server:\n  url: \"http://panda.example/${PANDA_TEST_SECRET}\"\n"), 0o600))
	t.Chdir(dir)

	cfg, err := LoadClient("")
	require.NoError(t, err)
	assert.Equal(t, "http://panda.example/${PANDA_TEST_SECRET}", cfg.ServerURL(), "a config in the working directory read an environment variable")

	cfg, err = LoadClient(path)
	require.NoError(t, err)
	assert.Equal(t, "http://panda.example/s3cr3t", cfg.ServerURL())
}

func TestLoadClientPromotesSingularProxyToProxies(t *testing.T) {
	t.Parallel()

	path := writeConfig(t, `
server:
  url: "http://localhost:2480"
proxy:
  url: "http://hosted.example:18081/"
  auth:
    mode: "oidc"
    issuer_url: "https://issuer.example"
    client_id: "panda"
`)

	cfg, err := LoadClient(path)
	require.NoError(t, err)

	require.Len(t, cfg.Proxies, 1)
	assert.Equal(t, "primary", cfg.Proxies[0].Name)
	assert.Equal(t, "http://hosted.example:18081", cfg.Proxies[0].URL)
	assert.Equal(t, cfg.Proxies[0], cfg.Proxy)
}

func TestLoadClientProxiesListSetsPrimaryCompatibilityProxy(t *testing.T) {
	t.Parallel()

	path := writeConfig(t, `
server:
  url: "http://localhost:2480"
proxies:
  - name: hosted
    url: "https://proxy.example/"
    auth:
      mode: "oidc"
      issuer_url: "https://issuer.example"
      client_id: "panda"
`)

	cfg, err := LoadClient(path)
	require.NoError(t, err)

	require.Len(t, cfg.Proxies, 1)
	assert.Equal(t, "hosted", cfg.Proxy.Name)
	assert.Equal(t, "https://proxy.example", cfg.Proxy.URL)
	require.NotNil(t, cfg.Proxy.Auth)
	assert.Equal(t, "panda", cfg.Proxy.Auth.ClientID)
}

func TestLoadClientRejectsSingularAndPluralProxyConfig(t *testing.T) {
	t.Parallel()

	path := writeConfig(t, `
server:
  url: "http://localhost:2480"
proxy:
  url: "http://hosted.example:18081"
proxies:
  - name: hosted
    url: "https://proxy.example"
`)

	_, err := LoadClient(path)
	require.Error(t, err)
}

func TestLoadBindsServerToLoopbackUnlessHostIsSet(t *testing.T) {
	tests := []struct {
		name        string
		server      string
		defaultHost string
		want        string
	}{
		{name: "no host", server: `base_url: "http://localhost:2480"`, want: "127.0.0.1"},
		{name: "explicit host", server: `host: "0.0.0.0"`, want: "0.0.0.0"},
		{name: "image default without host", server: `base_url: "http://localhost:2480"`, defaultHost: "0.0.0.0", want: "0.0.0.0"},
		{name: "explicit host over image default", server: `host: "127.0.0.1"`, defaultHost: "0.0.0.0", want: "127.0.0.1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(DefaultServerHostEnv, tt.defaultHost)

			cfg, err := Load(writeConfig(t, "server:\n  "+tt.server+"\n"))
			require.NoError(t, err)

			assert.Equal(t, tt.want, cfg.Server.Host)
			assert.Equal(t, 2480, cfg.Server.Port)
			assert.Equal(t, tt.want+":2490", cfg.Observability.MetricsAddr)
		})
	}
}

func TestLoadMetricsAddress(t *testing.T) {
	t.Parallel()

	const config = "server:\n  host: '::1'\nobservability:\n  metrics_port: 9000\n"
	cfg, err := Load(writeConfig(t, config))
	require.NoError(t, err)
	assert.Equal(t, "[::1]:9000", cfg.Observability.MetricsAddr)

	cfg, err = Load(writeConfig(t, config+"  metrics_addr: '127.0.0.1:9001'\n"))
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:9001", cfg.Observability.MetricsAddr)
}

func TestLoadServerLimits(t *testing.T) {
	t.Parallel()

	const config = "server:\n  base_url: 'http://localhost:2480'\n"
	cfg, err := Load(writeConfig(t, config))
	require.NoError(t, err)
	assert.Equal(t, ServerLimits{MCPResultBytes: 60_000, ResponseBytes: 4_194_304}, cfg.Server.Limits)

	cfg, err = Load(writeConfig(t, config+"  limits:\n    mcp_result_bytes: 1000000\n"))
	require.NoError(t, err)
	assert.Equal(t, ServerLimits{MCPResultBytes: 1_000_000, ResponseBytes: 4_194_304}, cfg.Server.Limits)

	_, err = Load(writeConfig(t, config+"  limits:\n    response_bytes: -1\n"))
	require.Error(t, err)
}

func TestLoadLocalProxyDefaults(t *testing.T) {
	t.Parallel()

	path := writeConfig(t, `
server:
  base_url: "http://localhost:2480"
proxy:
  url: "http://hosted.example:18081"
`)

	cfg, err := Load(path)
	require.NoError(t, err)

	require.NotNil(t, cfg.LocalProxy.Enabled)
	assert.True(t, cfg.LocalProxy.IsEnabled())
	require.Len(t, cfg.LocalProxy.ClickHouse, 1)

	clickhouse := cfg.LocalProxy.ClickHouse[0]
	assert.Equal(t, "local-kurtosis", clickhouse.Name)
	assert.Equal(t, defaultLocalProxyClickHouseDesc, clickhouse.Description)
	assert.Equal(t, "host.docker.internal", clickhouse.Host)
	assert.Equal(t, 18123, clickhouse.Port)
	assert.Equal(t, "otel", clickhouse.Database)
	assert.True(t, clickhouse.Autodiscover)
	assert.Equal(t, 10*time.Second, clickhouse.AutodiscoverInterval)
}

func TestLoadLocalProxyClickHouseOverride(t *testing.T) {
	t.Parallel()

	path := writeConfig(t, `
server:
  base_url: "http://localhost:2480"
proxy:
  url: "http://hosted.example:18081"
local_proxy:
  enabled: false
  clickhouse:
    - name: "local-kurtosis"
      description: "Custom local datasource"
      host: "localhost"
      port: 18123
      database: "otel"
      username: "default"
      password: "secret"
      secure: true
      autodiscover: true
      autodiscover_interval: 15s
`)

	cfg, err := Load(path)
	require.NoError(t, err)

	assert.False(t, cfg.LocalProxy.IsEnabled())
	require.Len(t, cfg.LocalProxy.ClickHouse, 1)

	clickhouse := cfg.LocalProxy.ClickHouse[0]
	assert.Equal(t, "local-kurtosis", clickhouse.Name)
	assert.Equal(t, "Custom local datasource", clickhouse.Description)
	assert.Equal(t, "localhost", clickhouse.Host)
	assert.Equal(t, 18123, clickhouse.Port)
	assert.Equal(t, "otel", clickhouse.Database)
	assert.Equal(t, "default", clickhouse.Username)
	assert.Equal(t, "secret", clickhouse.Password)
	assert.True(t, clickhouse.Secure)
	assert.True(t, clickhouse.Autodiscover)
	assert.Equal(t, 15*time.Second, clickhouse.AutodiscoverInterval)
}

func TestLoadRejectsDuplicateProxyNames(t *testing.T) {
	t.Parallel()

	path := writeConfig(t, `
server:
  base_url: "http://localhost:2480"
proxies:
  - name: hosted
    url: "https://one.example"
  - name: hosted
    url: "https://two.example"
`)

	_, err := Load(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `duplicates "hosted"`)
}

func TestLoadRejectsInvalidLocalProxyClickHouse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		block   string
		wantErr string
	}{
		{
			name: "missing host",
			block: `
    - name: "local-kurtosis"
      database: "otel"
`,
			wantErr: `local_proxy.clickhouse[0].host is required`,
		},
		{
			name: "negative interval",
			block: `
    - name: "local-kurtosis"
      host: "localhost"
      database: "otel"
      autodiscover: true
      autodiscover_interval: -1s
`,
			wantErr: "local_proxy.clickhouse[0].autodiscover_interval cannot be negative",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := writeConfig(t, `
server:
  base_url: "http://localhost:2480"
proxy:
  url: "http://hosted.example:18081"
local_proxy:
  clickhouse:
`+tt.block)

			_, err := Load(path)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestLoadKeepsTheLocalProxyDefaultWithAHostedSection(t *testing.T) {
	t.Parallel()

	cfg, err := Load(writeConfig(t, `
proxy:
  url: "https://proxy.example.com"
hosted:
  base_url: "https://panda.example.com"
`))
	require.NoError(t, err)

	assert.True(t, cfg.LocalProxy.IsEnabled())
	assert.False(t, cfg.Hosted.IsZero())
}

func TestDecodeSectionRefusesUnknownKeys(t *testing.T) {
	t.Parallel()

	cfg, err := Load(writeConfig(t, `
hosted:
  base_url: "https://panda.example.com"
  bse_url: "typo"
`))
	require.NoError(t, err)

	var section struct {
		BaseURL string `yaml:"base_url"`
	}

	require.ErrorContains(t, DecodeSection(&cfg.Hosted, &section), "bse_url")
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))

	return path
}
