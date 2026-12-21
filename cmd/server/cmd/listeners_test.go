package cmd

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/config"
)

func loadConfig(t *testing.T, content string) *config.Config {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	cfg, err := config.Load(path)
	require.NoError(t, err)

	return cfg
}

const hostedSection = `
hosted:
  base_url: "https://panda.example.com"
`

const delegatedProxy = `
proxy:
  url: "https://proxy.example.com"
  delegation_audience: "panda-proxy"
`

const hostedConfig = delegatedProxy + `
local_proxy:
  enabled: false
` + hostedSection

func TestAServerWithoutAHostedSectionRunsOneTrustedListener(t *testing.T) {
	t.Parallel()

	cfg := loadConfig(t, `
server:
  host: 127.0.0.1
  port: 2480
  base_url: "http://panda.local:2480"
  allowed_hosts: [operator.example.com]
`)

	listeners, closeListeners, err := composeListeners(t.Context(), logrus.New(), cfg)
	require.NoError(t, err)
	closeListeners()

	require.Nil(t, listeners.Public)
	require.NotNil(t, listeners.Trusted)
	assert.Equal(t, "127.0.0.1", listeners.Trusted.Host)
	assert.Equal(t, 2480, listeners.Trusted.Port)
	assert.Equal(t, "http://panda.local:2480", listeners.Trusted.BaseURL)
	assert.Equal(t, []string{"operator.example.com"}, listeners.Trusted.AllowedHosts)
}

func TestHostedSettingsAreExplicit(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		config  string
		wantErr string
	}{
		"local proxy left at its default": {
			config:  delegatedProxy + hostedSection,
			wantErr: "local_proxy.enabled",
		},
		"local proxy enabled": {
			config:  delegatedProxy + hostedSection + `local_proxy: {enabled: true}`,
			wantErr: "local_proxy.enabled",
		},
		"first proxy without a delegation audience": {
			config: `
proxies:
  - name: plain
    url: "https://plain.example.com"
  - name: delegated
    url: "https://proxy.example.com"
    delegation_audience: "panda-proxy"
local_proxy:
  enabled: false
` + hostedSection,
			wantErr: "proxies[0].delegation_audience",
		},
		"operator listener on every interface": {
			config:  hostedConfig + `server: {operator_address: "0.0.0.0:2481"}`,
			wantErr: "server.operator_address",
		},
		"operator listener on a LAN address": {
			config:  hostedConfig + `server: {operator_address: "192.168.1.10:2481"}`,
			wantErr: "server.operator_address",
		},
		"operator listener named localhost": {
			config:  hostedConfig + `server: {operator_address: "localhost:2481"}`,
			wantErr: "server.operator_address",
		},
		"operator listener without a hosted section": {
			config:  `server: {operator_address: "127.0.0.1:2481"}`,
			wantErr: "server.operator_address",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, _, err := composeListeners(t.Context(), logrus.New(), loadConfig(t, tc.config))
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestAHostedServerMayAddALoopbackOperatorListener(t *testing.T) {
	t.Parallel()

	for _, host := range []string{"127.0.0.1", "::1", "127.0.0.2"} {
		address := net.JoinHostPort(host, "2481")
		cfg := loadConfig(t, hostedConfig+`server: {operator_address: "`+address+`"}`)
		trusted, err := validateHostedConfig(cfg)
		require.NoError(t, err, address)
		require.NotNil(t, trusted)
		assert.Equal(t, host, trusted.Host)
		assert.Equal(t, 2481, trusted.Port)
	}
}

func TestComposeRefusesAHostedSectionWithUnknownKeys(t *testing.T) {
	t.Parallel()

	cfg := loadConfig(t, hostedConfig+`  databse_url: "postgres://typo"`)
	_, _, err := composeListeners(t.Context(), logrus.New(), cfg)
	require.ErrorContains(t, err, "databse_url")
}
