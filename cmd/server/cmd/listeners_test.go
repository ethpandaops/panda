package cmd

import (
	"context"
	"io"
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

func TestAServerWithoutAHostedSectionRunsOneTrustedListener(t *testing.T) {
	t.Parallel()

	cfg := loadConfig(t, `
server:
  host: 127.0.0.1
  port: 2480
  base_url: "http://panda.local:2480"
  allowed_hosts: [host.docker.internal]
`)

	listeners, closeListeners, err := composeListeners(context.Background(), logrus.New(), cfg)
	require.NoError(t, err)
	closeListeners()

	require.Nil(t, listeners.Public)
	require.NotNil(t, listeners.Trusted)
	assert.Equal(t, "127.0.0.1", listeners.Trusted.Host)
	assert.Equal(t, 2480, listeners.Trusted.Port)
	assert.Equal(t, "http://panda.local:2480", listeners.Trusted.BaseURL)
	assert.Equal(t, []string{"host.docker.internal"}, listeners.Trusted.AllowedHosts)
}

func TestHostedSettingsAreExplicit(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		config  string
		wantErr string
	}{
		"local proxy left at its default": {
			config: `
proxy:
  url: "https://proxy.example.com"
  delegation_audience: "panda-proxy"
` + hostedSection,
			wantErr: "hosted needs local_proxy.enabled: false",
		},
		"local proxy enabled": {
			config: `
proxy:
  url: "https://proxy.example.com"
  delegation_audience: "panda-proxy"
local_proxy:
  enabled: true
` + hostedSection,
			wantErr: "hosted needs local_proxy.enabled: false",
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
			wantErr: "hosted needs proxies[0].delegation_audience",
		},
		"operator listener on every interface": {
			config: `
server:
  operator_address: "0.0.0.0:2481"
proxy:
  url: "https://proxy.example.com"
  delegation_audience: "panda-proxy"
local_proxy:
  enabled: false
` + hostedSection,
			wantErr: "is not a loopback IP address",
		},
		"operator listener on a LAN address": {
			config: `
server:
  operator_address: "192.168.1.10:2481"
proxy:
  url: "https://proxy.example.com"
  delegation_audience: "panda-proxy"
local_proxy:
  enabled: false
` + hostedSection,
			wantErr: "is not a loopback IP address",
		},
		"operator listener named localhost": {
			config: `
server:
  operator_address: "localhost:2481"
proxy:
  url: "https://proxy.example.com"
  delegation_audience: "panda-proxy"
local_proxy:
  enabled: false
` + hostedSection,
			wantErr: "is not a loopback IP address",
		},
		"operator listener without a hosted section": {
			config: `
server:
  operator_address: "127.0.0.1:2481"
`,
			wantErr: "server.operator_address needs a hosted section",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, checkListenerConfig(loadConfig(t, tc.config)), tc.wantErr)
		})
	}
}

func TestAHostedServerMayAddALoopbackOperatorListener(t *testing.T) {
	t.Parallel()

	for _, address := range []string{"127.0.0.1:2481", "[::1]:2481", "127.0.0.2:2481"} {
		cfg := loadConfig(t, `
server:
  operator_address: "`+address+`"
proxy:
  url: "https://proxy.example.com"
  delegation_audience: "panda-proxy"
local_proxy:
  enabled: false
`+hostedSection)

		assert.NoError(t, checkListenerConfig(cfg), address)
	}
}

func TestComposeRefusesAHostedSectionWithUnknownKeys(t *testing.T) {
	t.Parallel()

	log := logrus.New()
	log.SetOutput(io.Discard)

	cfg := loadConfig(t, `
proxy:
  url: "https://proxy.example.com"
  delegation_audience: "panda-proxy"
local_proxy:
  enabled: false
hosted:
  base_url: "https://panda.example.com"
  databse_url: "postgres://typo"
`)

	_, _, err := composeListeners(context.Background(), log, cfg)
	require.ErrorContains(t, err, "databse_url")
}
