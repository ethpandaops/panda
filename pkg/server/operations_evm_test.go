package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	authclient "github.com/ethpandaops/panda/pkg/auth/client"
	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/proxy"
)

func authedService(t *testing.T) *service {
	t.Helper()

	svc := newNetworkOperationService()

	ctrl, path := newTestController(t, &fakeAuthClient{})
	seedTokens(t, path, &authclient.Tokens{AccessToken: "at", ExpiresAt: time.Now().Add(time.Hour)})
	svc.credentials = ctrl

	return svc
}

func TestFaucetRequiresAuth(t *testing.T) {
	args := map[string]any{"network": "fusaka-devnet-3", "address": "0x1111111111111111111111111111111111111111"}

	t.Run("no credential controller", func(t *testing.T) {
		svc := newNetworkOperationService()
		rec := httptest.NewRecorder()

		require.True(t, serveAsOperator(svc, "evm.faucet_start", rec, newNetworkOpRequest(t, args)))
		require.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("controller present but not logged in", func(t *testing.T) {
		svc := newNetworkOperationService()
		ctrl, _ := newTestController(t, &fakeAuthClient{})
		svc.credentials = ctrl
		require.False(t, ctrl.Status().Authenticated)

		rec := httptest.NewRecorder()
		require.True(t, serveAsOperator(svc, "evm.faucet_start", rec, newNetworkOpRequest(t, args)))
		require.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("a connection claims with its own credentials", func(t *testing.T) {
		svc := newNetworkOperationService()
		conn := svc.connectionAuthority(&grant.Connection{
			Principal: "alice", GrantID: "grt_alice", Permissions: grant.Permissions{Features: []string{proxy.FeatureFaucet}}, ProxyHeaders: testProxyHeaders,
		})

		args := map[string]any{"network": "does-not-exist", "address": "0x1111111111111111111111111111111111111111"}
		r := newNetworkOpRequest(t, args)
		rec := httptest.NewRecorder()

		require.True(t, svc.serveOperation("evm.faucet_start", rec, r.WithContext(withAuthority(r.Context(), conn))))
		require.Equal(t, http.StatusNotFound, rec.Code, "the faucet asked a connection for the server's own sign-in: %s", rec.Body.String())
	})
}

func TestFaucetAuthenticatedResolution(t *testing.T) {
	t.Run("unknown network", func(t *testing.T) {
		svc := authedService(t)
		rec := httptest.NewRecorder()

		args := map[string]any{"network": "does-not-exist", "address": "0x1111111111111111111111111111111111111111"}
		require.True(t, serveAsOperator(svc, "evm.faucet_start", rec, newNetworkOpRequest(t, args)))
		require.Equal(t, http.StatusNotFound, rec.Code)
	})

	t.Run("missing address arg", func(t *testing.T) {
		svc := authedService(t)
		rec := httptest.NewRecorder()

		args := map[string]any{"network": "fusaka-devnet-3"}
		require.True(t, serveAsOperator(svc, "evm.faucet_start", rec, newNetworkOpRequest(t, args)))
		require.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("invalid amount arg", func(t *testing.T) {
		svc := authedService(t)
		rec := httptest.NewRecorder()
		args := map[string]any{
			"network": "fusaka-devnet-3", "address": "0x1111111111111111111111111111111111111111",
			"amount_wei": "-1",
		}
		require.True(t, serveAsOperator(svc, "evm.faucet_start", rec, newNetworkOpRequest(t, args)))
		require.Equal(t, http.StatusBadRequest, rec.Code)
	})
}
