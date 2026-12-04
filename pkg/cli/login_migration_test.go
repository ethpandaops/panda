package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/auth/store"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

const (
	advertisedIssuer = "https://idp.example/application/o/panda-proxy/"
	legacyIssuer     = "https://legacy-idp.example"
)

type loginMigrationStub struct {
	url     string
	logouts atomic.Int32
}

// newLoginMigrationStub serves both the proxy's /auth/metadata and the local
// server's auth API, which still signs in through serverIssuer.
func newLoginMigrationStub(t *testing.T, serverIssuer string) *loginMigrationStub {
	t.Helper()

	stub := &loginMigrationStub{}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/metadata":
			_ = json.NewEncoder(w).Encode(proxy.AuthMetadataResponse{
				Enabled: true, Mode: "oidc", IssuerURL: advertisedIssuer, ClientID: "panda-proxy",
			})
		case "/api/v1/auth/status":
			_ = json.NewEncoder(w).Encode(serverapi.AuthStatusResponse{
				Enabled: true, Authenticated: true, IssuerURL: serverIssuer, ClientID: "panda-proxy",
			})
		case "/api/v1/auth/logout":
			stub.logouts.Add(1)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)

	stub.url = ts.URL

	return stub
}

func writeMigrationConfig(t *testing.T, content string) string {
	t.Helper()

	original := cfgFile
	path := filepath.Join(t.TempDir(), "config.yaml")

	require.NoError(t, os.WriteFile(path, []byte(content), 0o640))

	cfgFile = path
	t.Cleanup(func() { cfgFile = original })

	return path
}

func writeCredential(t *testing.T, configPath, issuer, clientID, resource string) string {
	t.Helper()

	path := filepath.Join(filepath.Dir(configPath), "credentials",
		store.CredentialNamespaceKey(issuer, clientID, resource)+".json")

	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(`{"access_token":"x"}`), 0o600))
	require.NoError(t, os.WriteFile(path+".lock", nil, 0o600))

	return path
}

func initStyleConfig(serverURL, proxyURL, mode, issuer, clientID string) string {
	return fmt.Sprintf(`# panda configuration

server:
  url: %q

proxy:
  url: %q # hosted proxy
  auth:
    mode: %q
    issuer_url: %q   # set by panda init
    client_id: %q

    refresh_token_ttl: 720h
`, serverURL, proxyURL, mode, issuer, clientID)
}

func TestMigrateProxyLoginMovesStaleIssuer(t *testing.T) {
	stub := newLoginMigrationStub(t, legacyIssuer)
	path := writeMigrationConfig(t, initStyleConfig(stub.url, stub.url, "oidc", legacyIssuer, "legacy-client"))

	oldCredential := writeCredential(t, path, legacyIssuer, "legacy-client", "")
	otherCredential := writeCredential(t, path, advertisedIssuer, "panda-proxy", "")

	migration, err := migrateProxyLogin(t.Context())
	require.NoError(t, err)
	require.NotNil(t, migration)
	assert.Equal(t, legacyIssuer, migration.oldIssuer)
	assert.Equal(t, advertisedIssuer, migration.newIssuer)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, `# panda configuration

server:
  url: "`+stub.url+`"

proxy:
  url: "`+stub.url+`" # hosted proxy
  auth:
    mode: "oidc"
    issuer_url: "`+advertisedIssuer+`" # set by panda init
    client_id: "panda-proxy"

    refresh_token_ttl: 720h
`, string(data))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())

	assert.NoFileExists(t, oldCredential)
	assert.NoFileExists(t, oldCredential+".lock")
	assert.FileExists(t, otherCredential)
	assert.Equal(t, int32(1), stub.logouts.Load())

	again, err := migrateProxyLogin(t.Context())
	require.NoError(t, err)
	assert.Nil(t, again)

	unchanged, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(data), string(unchanged))
	assert.Equal(t, int32(1), stub.logouts.Load())
}

func TestMigrateProxyLoginAddsKeysToLegacyConfig(t *testing.T) {
	stub := newLoginMigrationStub(t, advertisedIssuer)
	path := writeMigrationConfig(t, fmt.Sprintf(`server:
  url: %q
proxy:
  url: %q
  auth:
    client_id: "panda"
`, stub.url, stub.url))

	oldCredential := writeCredential(t, path, stub.url, "panda", stub.url)

	migration, err := migrateProxyLogin(t.Context())
	require.NoError(t, err)
	require.NotNil(t, migration)
	assert.Equal(t, stub.url, migration.oldIssuer)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf(`server:
  url: %q
proxy:
  url: %q
  auth:
    mode: "oidc"
    issuer_url: %q
    client_id: "panda-proxy"
`, stub.url, stub.url, advertisedIssuer), string(data))

	assert.NoFileExists(t, oldCredential)
	assert.Zero(t, stub.logouts.Load(), "the server already signs in elsewhere, so its credentials are not touched")
}

func TestMigrateProxyLoginUpdatesUserOverride(t *testing.T) {
	stub := newLoginMigrationStub(t, legacyIssuer)
	path := writeMigrationConfig(t, initStyleConfig(stub.url, stub.url, "oidc", legacyIssuer, "panda-proxy"))

	userPath := filepath.Join(filepath.Dir(path), "config.user.yaml")
	require.NoError(t, os.WriteFile(userPath, []byte("proxy:\n  auth:\n    issuer_url: \"https://older-idp.example\"\n"), 0o644))

	migration, err := migrateProxyLogin(t.Context())
	require.NoError(t, err)
	require.NotNil(t, migration)
	assert.Equal(t, "https://older-idp.example", migration.oldIssuer)

	userData, err := os.ReadFile(userPath)
	require.NoError(t, err)
	assert.Equal(t, "proxy:\n  auth:\n    issuer_url: \""+advertisedIssuer+"\"\n", string(userData))
}

func TestMigrateProxyLoginLeavesOtherConfigsAlone(t *testing.T) {
	stub := newLoginMigrationStub(t, legacyIssuer)

	tests := map[string]string{
		"current issuer": initStyleConfig(stub.url, stub.url, "oidc", advertisedIssuer, "panda-proxy"),
		"service account": fmt.Sprintf(`server:
  url: %q
proxy:
  url: %q
  auth:
    mode: client_credentials
    issuer_url: %q
    client_id: ci
    username: ci
    password: secret
`, stub.url, stub.url, legacyIssuer),
	}

	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			path := writeMigrationConfig(t, content)

			migration, err := migrateProxyLogin(t.Context())
			require.NoError(t, err)
			assert.Nil(t, migration)

			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, content, string(data))
		})
	}

	assert.Zero(t, stub.logouts.Load())
}

func TestMigrateProxyLoginUnreachableProxy(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	ts.Close()

	content := initStyleConfig(ts.URL, ts.URL, "oidc", legacyIssuer, "panda-proxy")
	path := writeMigrationConfig(t, content)

	migration, err := migrateProxyLogin(t.Context())
	require.ErrorIs(t, err, errProxyLoginUnknown)
	assert.Nil(t, migration)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, content, string(data))
}
