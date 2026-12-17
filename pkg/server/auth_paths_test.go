package server

import (
	"context"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"

	authclient "github.com/ethpandaops/panda/pkg/auth/client"
	authstore "github.com/ethpandaops/panda/pkg/auth/store"
	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

func TestCredentialPathMatchesProxyTokenSource(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		pc   config.ProxyConfig
	}{
		{
			name: "oauth issuer differs from url",
			pc: config.ProxyConfig{URL: "https://proxy.example", Auth: &config.ProxyAuthConfig{
				Mode: "oauth", IssuerURL: "https://issuer.example", ClientID: "panda",
			}},
		},
		{
			name: "oauth no explicit issuer",
			pc: config.ProxyConfig{URL: "https://proxy.example", Auth: &config.ProxyAuthConfig{
				Mode: "oauth", ClientID: "panda",
			}},
		},
		{
			name: "oidc external issuer",
			pc: config.ProxyConfig{URL: "https://proxy.example", Auth: &config.ProxyAuthConfig{
				Mode: "oidc", IssuerURL: "https://issuer.example", ClientID: "panda",
			}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			proxyPath := authstore.New(logrus.New(), authstore.Config{
				IssuerURL: tt.pc.ResolvedAuthIssuerURL(),
				ClientID:  tt.pc.Auth.ClientID,
				Resource:  tt.pc.ResolvedAuthResource(),
			}).Path()

			ctrl := newCredentialController(logrus.New(), buildProxyAuthMetadata(&config.Config{Proxy: tt.pc}))
			require.NotNil(t, ctrl)
			require.Equal(t, proxyPath, ctrl.Status().CredentialsPath)
		})
	}
}

func TestRunLoginDropsSupersededAttempt(t *testing.T) {
	t.Parallel()

	fake := &fakeAuthClient{
		pollResp: &authclient.Tokens{AccessToken: "at", RefreshToken: "rt", ExpiresAt: time.Now().Add(time.Hour)},
	}
	ctrl, path := newTestController(t, fake)

	current := &pendingLogin{state: serverapi.AuthLoginPending, cancel: func() {}}
	ctrl.pending = current

	old := &pendingLogin{state: serverapi.AuthLoginPending, cancel: func() {}}
	ctrl.runLogin(context.Background(), fake, &authclient.DeviceAuth{DeviceCode: "d"}, old)

	require.False(t, ctrl.Status().Authenticated, "superseded attempt must not persist tokens")
	require.NoFileExists(t, path)
	require.Equal(t, serverapi.AuthLoginPending, ctrl.LoginState().State)
	ctrl.runLogin(t.Context(), fake, &authclient.DeviceAuth{DeviceCode: "new"}, current)
	require.True(t, ctrl.Status().Authenticated)
	require.FileExists(t, path)
}
