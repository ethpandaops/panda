package hosted

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/auth/client"
	"github.com/ethpandaops/panda/pkg/grant"
)

func TestPandaSignsInAsAPersonApprovedConnection(t *testing.T) {
	t.Parallel()

	srv := httptest.NewUnstartedServer(nil)
	base := "http://" + srv.Listener.Addr().String()

	env := newTestEnv(t, func(c *Config) { c.BaseURL = base })
	srv.Config.Handler = env.handler
	srv.Start()
	t.Cleanup(srv.Close)

	env.idp.AddUser("alice")
	session := env.login("alice")

	log := logrus.New()
	log.SetOutput(io.Discard)

	cfg := client.Config{
		IssuerURL:    base,
		ClientID:     deviceClientID,
		Scopes:       []string{pandaScope, "offline_access"},
		DeviceParams: url.Values{"agent_name": {"panda CLI"}},
	}
	panda := client.New(log, cfg)
	ctx := context.Background()

	device, err := panda.BeginDeviceLogin(ctx)
	require.NoError(t, err)

	consent := decodeJSON[consentView](t, env.web(http.MethodGet, "/device/"+device.UserCode, session, nil))
	assert.Equal(t, "panda CLI", consent.Agent.Name)

	approve := env.web(http.MethodPost, "/device/"+device.UserCode, session,
		map[string]any{"decision": "allow", "permissions": Permissions{Datasources: []string{"clickhouse/xatu"}}})
	require.Equal(t, http.StatusOK, approve.Code, approve.Body.String())

	tokens, err := panda.PollDeviceLogin(ctx, device)
	require.NoError(t, err)
	require.NotEmpty(t, tokens.RefreshToken)

	whoami := func(access string) (int, grant.Connection) {
		rec := env.do(testRequest{method: http.MethodGet, target: "/test/whoami", headers: map[string]string{"Authorization": "Bearer " + access}})
		if rec.Code != http.StatusOK {
			return rec.Code, grant.Connection{}
		}

		return rec.Code, decodeJSON[grant.Connection](t, rec)
	}

	status, conn := whoami(tokens.AccessToken)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, []string{"clickhouse/xatu"}, conn.Permissions.Datasources)
	assert.Empty(t, conn.Permissions.Features)

	require.NoError(t, client.Revoke(ctx, log, cfg, tokens.AccessToken))
	status, _ = whoami(tokens.AccessToken)
	assert.Equal(t, http.StatusUnauthorized, status)

	refreshed, err := panda.Refresh(ctx, tokens.RefreshToken)
	require.NoError(t, err)

	status, _ = whoami(refreshed.AccessToken)
	require.Equal(t, http.StatusOK, status)

	require.NoError(t, client.Revoke(ctx, log, cfg, refreshed.RefreshToken))

	status, _ = whoami(refreshed.AccessToken)
	assert.Equal(t, http.StatusUnauthorized, status, "the connection still worked after panda signed out")

	_, err = panda.Refresh(ctx, refreshed.RefreshToken)
	assert.Error(t, err, "a revoked connection refreshed")
}
