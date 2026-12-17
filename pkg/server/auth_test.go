package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"

	authclient "github.com/ethpandaops/panda/pkg/auth/client"
	authstore "github.com/ethpandaops/panda/pkg/auth/store"
	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

type fakeAuthClient struct {
	beginResp *authclient.DeviceAuth
	beginErr  error

	pollResp *authclient.Tokens
	pollErr  error
	pollGate chan struct{}

	beginCalls atomic.Int64
	pollCalls  atomic.Int64
}

func (f *fakeAuthClient) Login(_ context.Context) (*authclient.Tokens, error) {
	return nil, errors.New("unused")
}

func (f *fakeAuthClient) BeginDeviceLogin(_ context.Context) (*authclient.DeviceAuth, error) {
	f.beginCalls.Add(1)

	return f.beginResp, f.beginErr
}

func (f *fakeAuthClient) PollDeviceLogin(ctx context.Context, _ *authclient.DeviceAuth) (*authclient.Tokens, error) {
	f.pollCalls.Add(1)

	if f.pollGate != nil {
		select {
		case <-f.pollGate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	return f.pollResp, f.pollErr
}

func (f *fakeAuthClient) Refresh(_ context.Context, _ string) (*authclient.Tokens, error) {
	return nil, errors.New("unused")
}

func (f *fakeAuthClient) ExchangeToken(_ context.Context, _ authclient.TokenExchange) (*authclient.Tokens, error) {
	return nil, errors.New("not implemented")
}

func (f *fakeAuthClient) ClientCredentials(_ context.Context) (*authclient.Tokens, error) {
	return nil, errors.New("unused")
}

func newTestController(t *testing.T, fake authclient.Client) (*credentialController, string) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "creds.json")

	return &credentialController{
		log:    logrus.New(),
		target: credentialTarget{issuerURL: "https://issuer.example", clientID: "panda", enabled: true},
		newClient: func(credentialTarget) authclient.Client {
			return fake
		},
		newStore: func(_ credentialTarget, c authclient.Client) authstore.Store {
			return authstore.New(logrus.New(), authstore.Config{Path: path, AuthClient: c})
		},
	}, path
}

func seedTokens(t *testing.T, path string, tokens *authclient.Tokens) {
	t.Helper()
	require.NoError(t, authstore.New(logrus.New(), authstore.Config{Path: path}).Save(tokens))
}

func TestCredentialControllerStatus(t *testing.T) {
	t.Parallel()

	now := time.Now()

	tests := []struct {
		name          string
		seed          *authclient.Tokens
		wantAuthed    bool
		wantExpired   bool
		wantRefresh   bool
		wantRefreshTS bool
	}{
		{
			name:       "no credentials",
			seed:       nil,
			wantAuthed: false,
		},
		{
			name:          "valid access with refresh",
			seed:          &authclient.Tokens{AccessToken: "a", RefreshToken: "r", ExpiresAt: now.Add(time.Hour), RefreshTokenIssuedAt: now},
			wantAuthed:    true,
			wantExpired:   false,
			wantRefresh:   true,
			wantRefreshTS: true,
		},
		{
			name:        "expired access but refresh present",
			seed:        &authclient.Tokens{AccessToken: "a", RefreshToken: "r", ExpiresAt: now.Add(-time.Minute)},
			wantAuthed:  true,
			wantExpired: true,
			wantRefresh: true,
		},
		{
			name:        "expired access no refresh",
			seed:        &authclient.Tokens{AccessToken: "a", ExpiresAt: now.Add(-time.Minute)},
			wantAuthed:  false,
			wantExpired: true,
			wantRefresh: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl, path := newTestController(t, &fakeAuthClient{})
			if tt.seed != nil {
				seedTokens(t, path, tt.seed)
			}

			st := ctrl.Status()

			require.True(t, st.Enabled)
			require.Equal(t, path, st.CredentialsPath)
			require.Equal(t, tt.wantAuthed, st.Authenticated)
			require.Equal(t, tt.wantExpired, st.Expired)
			require.Equal(t, tt.wantRefresh, st.RefreshTokenPresent)
			require.Equal(t, tt.wantRefreshTS, st.RefreshTokenIssuedAt != nil)
		})
	}
}

func TestCredentialControllerLoginSucceeds(t *testing.T) {
	t.Parallel()

	fake := &fakeAuthClient{
		beginResp: &authclient.DeviceAuth{
			DeviceCode: "secret-device-code", UserCode: "WXYZ-1234",
			VerificationURI: "https://issuer.example/device", ExpiresIn: 600, Interval: 5,
		},
		pollResp: &authclient.Tokens{AccessToken: "at", RefreshToken: "rt", ExpiresAt: time.Now().Add(time.Hour)},
	}

	ctrl, path := newTestController(t, fake)

	resp, err := ctrl.BeginLogin(context.Background())
	require.NoError(t, err)
	require.True(t, resp.Enabled)
	require.Equal(t, "WXYZ-1234", resp.UserCode)
	require.Equal(t, "https://issuer.example/device", resp.VerificationURI)

	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "secret-device-code")

	require.Eventually(t, func() bool {
		return ctrl.LoginState().State == serverapi.AuthLoginAuthenticated
	}, 2*time.Second, 10*time.Millisecond)

	st := ctrl.Status()
	require.True(t, st.Authenticated)
	require.True(t, st.RefreshTokenPresent)

	stored, err := authstore.New(logrus.New(), authstore.Config{Path: path}).Load()
	require.NoError(t, err)
	require.Equal(t, "at", stored.AccessToken)
}

func TestCredentialControllerLoginWaitsForDiscovery(t *testing.T) {
	t.Parallel()

	for _, discoverErr := range []error{nil, errors.New("proxy unreachable")} {
		fake := &fakeAuthClient{
			beginResp: &authclient.DeviceAuth{DeviceCode: "d", UserCode: "U", ExpiresIn: 600},
			pollResp:  &authclient.Tokens{AccessToken: "at", RefreshToken: "rt", ExpiresAt: time.Now().Add(time.Hour)},
		}

		ctrl, path := newTestController(t, fake)

		started := make(chan string)
		release := make(chan struct{})
		ctrl.discover = func(context.Context) error {
			stored, err := authstore.New(logrus.New(), authstore.Config{Path: path}).Load()
			require.NoError(t, err)
			started <- stored.AccessToken
			<-release

			return discoverErr
		}

		_, err := ctrl.BeginLogin(context.Background())
		require.NoError(t, err)

		require.Equal(t, "at", <-started, "discovery runs with the new tokens already saved")
		require.Equal(t, serverapi.AuthLoginPending, ctrl.LoginState().State)

		close(release)

		require.Eventually(t, func() bool {
			return ctrl.LoginState().State == serverapi.AuthLoginAuthenticated
		}, 2*time.Second, 10*time.Millisecond)
	}
}

func TestCredentialControllerLoginBeginError(t *testing.T) {
	t.Parallel()

	fake := &fakeAuthClient{beginErr: errors.New("device endpoint unavailable")}
	ctrl, _ := newTestController(t, fake)

	_, err := ctrl.BeginLogin(context.Background())
	require.Error(t, err)
	require.Contains(t, err.Error(), "device endpoint unavailable")
	require.Equal(t, serverapi.AuthLoginNone, ctrl.LoginState().State, "no pending login recorded on begin error")
}

func TestCredentialControllerLoginPollError(t *testing.T) {
	t.Parallel()

	fake := &fakeAuthClient{
		beginResp: &authclient.DeviceAuth{DeviceCode: "d", UserCode: "U", ExpiresIn: 600},
		pollErr:   errors.New("authorization was denied"),
	}
	ctrl, _ := newTestController(t, fake)

	_, err := ctrl.BeginLogin(context.Background())
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return ctrl.LoginState().State == serverapi.AuthLoginError
	}, 2*time.Second, 10*time.Millisecond)

	require.Contains(t, ctrl.LoginState().Error, "denied")
}

func TestCredentialControllerLoginSaveError(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o600))

	badPath := filepath.Join(blocker, "creds.json")

	fake := &fakeAuthClient{
		beginResp: &authclient.DeviceAuth{DeviceCode: "d", UserCode: "U", ExpiresIn: 600},
		pollResp:  &authclient.Tokens{AccessToken: "at", RefreshToken: "rt", ExpiresAt: time.Now().Add(time.Hour)},
	}

	ctrl := &credentialController{
		log:       logrus.New(),
		target:    credentialTarget{issuerURL: "https://i", clientID: "panda", enabled: true},
		newClient: func(credentialTarget) authclient.Client { return fake },
		newStore: func(_ credentialTarget, c authclient.Client) authstore.Store {
			return authstore.New(logrus.New(), authstore.Config{Path: badPath, AuthClient: c})
		},
	}

	_, err := ctrl.BeginLogin(context.Background())
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return ctrl.LoginState().State == serverapi.AuthLoginError
	}, 2*time.Second, 10*time.Millisecond)
}

func TestCredentialControllerLogout(t *testing.T) {
	t.Parallel()

	fake := &fakeAuthClient{}
	ctrl, path := newTestController(t, fake)
	seedTokens(t, path, &authclient.Tokens{AccessToken: "a", RefreshToken: "r", ExpiresAt: time.Now().Add(time.Hour)})

	require.True(t, ctrl.Status().Authenticated)
	require.NoError(t, ctrl.Logout())
	require.False(t, ctrl.Status().Authenticated)
}

func TestCredentialControllerLogoutCancelsPendingLogin(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	fake := &fakeAuthClient{
		beginResp: &authclient.DeviceAuth{DeviceCode: "d", UserCode: "U", ExpiresIn: 600},
		pollResp:  &authclient.Tokens{AccessToken: "at", ExpiresAt: time.Now().Add(time.Hour)},
		pollGate:  gate,
	}
	ctrl, _ := newTestController(t, fake)

	_, err := ctrl.BeginLogin(context.Background())
	require.NoError(t, err)
	require.Equal(t, serverapi.AuthLoginPending, ctrl.LoginState().State)

	require.NoError(t, ctrl.Logout())
	require.Equal(t, serverapi.AuthLoginNone, ctrl.LoginState().State)

	close(gate)
}

func TestAuthHandlersWithoutInteractiveLogin(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(http.StatusForbidden) }))
	defer issuer.Close()
	for _, auth := range []*config.ProxyAuthConfig{nil, {Mode: "client_credentials", IssuerURL: issuer.URL, ClientID: "service"}} {
		meta := buildProxyAuthMetadata(&config.Config{Proxy: config.ProxyConfig{URL: issuer.URL, Auth: auth}})
		require.False(t, meta.Enabled)
		s := &service{credentials: newCredentialController(logrus.New(), meta)}

		var status serverapi.AuthStatusResponse
		rec := callJSON(t, s.handleAuthStatus, http.MethodGet)
		require.Equal(t, http.StatusOK, rec.Code)
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &status))
		require.False(t, status.Enabled)

		var login serverapi.AuthLoginResponse
		rec = callJSON(t, s.handleAuthLogin, http.MethodPost)
		require.Equal(t, http.StatusOK, rec.Code)
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &login))
		require.False(t, login.Enabled)

		var state serverapi.AuthLoginStateResponse
		rec = callJSON(t, s.handleAuthLoginState, http.MethodGet)
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &state))
		require.Equal(t, serverapi.AuthLoginNone, state.State)

		rec = callJSON(t, s.handleAuthLogout, http.MethodPost)
		require.Equal(t, http.StatusOK, rec.Code)
	}
	require.Zero(t, calls.Load())
	meta := buildProxyAuthMetadata(&config.Config{Proxy: config.ProxyConfig{URL: issuer.URL, Auth: &config.ProxyAuthConfig{Mode: "oauth", ClientID: "panda"}}})
	s := &service{credentials: newCredentialController(logrus.New(), meta)}
	rec := callJSON(t, s.handleAuthLogin, http.MethodPost)
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Positive(t, calls.Load())
}

func TestAuthStatusHandlerReportsController(t *testing.T) {
	t.Parallel()

	ctrl, path := newTestController(t, &fakeAuthClient{})
	seedTokens(t, path, &authclient.Tokens{AccessToken: "a", RefreshToken: "r", ExpiresAt: time.Now().Add(time.Hour)})

	s := &service{credentials: ctrl}

	rec := callJSON(t, s.handleAuthStatus, http.MethodGet)
	require.Equal(t, http.StatusOK, rec.Code)

	var status serverapi.AuthStatusResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &status))
	require.True(t, status.Enabled)
	require.True(t, status.Authenticated)
	require.True(t, status.RefreshTokenPresent)

	require.NotContains(t, rec.Body.String(), `"access_token"`)
	require.NotContains(t, rec.Body.String(), `"refresh_token"`)
}

func callJSON(t *testing.T, h http.HandlerFunc, method string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, "/api/v1/auth", nil)
	rec := httptest.NewRecorder()
	h(rec, req)

	return rec
}
