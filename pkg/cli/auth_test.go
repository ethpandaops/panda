package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

func TestRunAuthStatusReportsAuthenticated(t *testing.T) {
	expires := time.Now().Add(time.Hour)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/auth/status", r.URL.Path)
		require.Equal(t, http.MethodGet, r.Method)

		_ = json.NewEncoder(w).Encode(serverapi.AuthStatusResponse{
			Enabled:             true,
			Authenticated:       true,
			IssuerURL:           "https://issuer.example",
			ClientID:            "panda",
			ExpiresAt:           &expires,
			RefreshTokenPresent: true,
			CredentialsPath:     "/home/panda/.config/panda/credentials/abc.json",
		})
	}))
	defer server.Close()

	setClientConfig(t, server.URL)

	output := captureStdout(t, func() {
		require.NoError(t, runAuthStatus(testCommand(), nil))
	})

	assert.Contains(t, output, "Status: Authenticated")
	assert.Contains(t, output, "Refresh token: present")
	assert.Contains(t, output, "https://issuer.example")
}

func TestRunAuthStatusNotEnabled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(serverapi.AuthStatusResponse{Enabled: false})
	}))
	defer server.Close()

	setClientConfig(t, server.URL)

	output := captureStdout(t, func() {
		require.NoError(t, runAuthStatus(testCommand(), nil))
	})

	assert.Contains(t, output, "not enabled")
}

func TestRunAuthStatusServerUnreachable(t *testing.T) {
	// Point at a closed port so the call fails — the CLI cannot operate without
	// a running server and must surface an error rather than touch any file.
	setClientConfig(t, "http://127.0.0.1:1")

	err := runAuthStatus(testCommand(), nil)
	require.Error(t, err)
}

func TestRunAuthLoginShowsCodeAndCompletes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/infrastructure" {
			_ = json.NewEncoder(w).Encode(serverapi.InfrastructureResponse{Access: []access.Entry{{
				IssuerURL: "https://id.example.com/", ClientID: "people",
				Kubernetes: []access.Cluster{{Name: "eu"}, {Name: "us"}},
			}}})

			return
		}

		require.Equal(t, "/api/v1/auth/login", r.URL.Path)

		switch r.Method {
		case http.MethodPost:
			_ = json.NewEncoder(w).Encode(serverapi.AuthLoginResponse{
				Enabled:         true,
				UserCode:        "WXYZ-1234",
				VerificationURI: "https://issuer.example/activate",
				ExpiresIn:       600,
				Interval:        1,
			})
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(serverapi.AuthLoginStateResponse{
				State: serverapi.AuthLoginAuthenticated,
			})
		default:
			http.Error(w, "unexpected", http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()

	setClientConfig(t, server.URL)

	output := captureStdout(t, func() {
		require.NoError(t, runAuthLogin(testCommand(), nil))
	})

	assert.Contains(t, output, "WXYZ-1234")
	assert.Contains(t, output, "https://issuer.example/activate")
	assert.Contains(t, output, "Authenticated.")
	assert.Contains(t, output, "The proxy lists 2 Kubernetes clusters for you. Run 'panda kube login'")
}

func TestRunAuthLoginReportsServerError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			_ = json.NewEncoder(w).Encode(serverapi.AuthLoginResponse{
				Enabled: true, UserCode: "U", VerificationURI: "https://v", Interval: 1,
			})
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(serverapi.AuthLoginStateResponse{
				State: serverapi.AuthLoginError, Error: "authorization was denied",
			})
		}
	}))
	defer server.Close()

	setClientConfig(t, server.URL)

	captureStdout(t, func() {
		err := runAuthLogin(testCommand(), nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "denied")
	})
}

func TestRunAuthLoginNotEnabled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(serverapi.AuthLoginResponse{Enabled: false})
	}))
	defer server.Close()

	setClientConfig(t, server.URL)

	output := captureStdout(t, func() {
		require.NoError(t, runAuthLogin(testCommand(), nil))
	})

	assert.Contains(t, output, "not enabled")
}

func TestRunAuthLogout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/auth/logout", r.URL.Path)
		require.Equal(t, http.MethodPost, r.Method)

		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	}))
	defer server.Close()

	setClientConfig(t, server.URL)

	output := captureStdout(t, func() {
		require.NoError(t, runAuthLogout(testCommand(), nil))
	})

	assert.Contains(t, output, "Removed")
}

func TestAuthRequiredHint(t *testing.T) {
	tests := []struct {
		name   string
		status serverapi.AuthStatusResponse
		want   string
	}{
		{"auth disabled", serverapi.AuthStatusResponse{}, ""},
		{"signed in", serverapi.AuthStatusResponse{Enabled: true, Authenticated: true}, ""},
		{"not signed in", serverapi.AuthStatusResponse{Enabled: true}, "not signed in"},
		{"expired, refreshable", serverapi.AuthStatusResponse{Enabled: true, Authenticated: true, Expired: true, RefreshTokenPresent: true}, ""},
		{"expired, no refresh token", serverapi.AuthStatusResponse{Enabled: true, Authenticated: true, Expired: true}, "session has expired"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/api/v1/auth/status", r.URL.Path)
				_ = json.NewEncoder(w).Encode(tt.status)
			}))
			defer server.Close()

			setClientConfig(t, server.URL)

			hint := authRequiredHint(context.Background(), buildCmd)
			if tt.want == "" {
				assert.Empty(t, hint)

				return
			}

			assert.Contains(t, hint, tt.want)
			assert.Contains(t, hint, "panda auth login")
		})
	}
}

func TestAuthRequiredHintSkipsSetupCommandsWithoutProbing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("setup commands must not probe auth status")
	}))
	defer server.Close()

	setClientConfig(t, server.URL)

	assert.Empty(t, authRequiredHint(context.Background(), authStatusCmd))
	assert.Empty(t, authRequiredHint(context.Background(), initCmd))
}

func TestAuthRequiredHintIgnoresUnreachableServer(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	setClientConfig(t, server.URL)
	server.Close()

	assert.Empty(t, authRequiredHint(context.Background(), buildStatusCmd))
}
