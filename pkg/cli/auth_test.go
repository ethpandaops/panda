package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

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

func loginServer(t *testing.T, entries []access.Entry) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/infrastructure":
			_ = json.NewEncoder(w).Encode(serverapi.InfrastructureResponse{Access: entries})
		case r.URL.Path == "/api/v1/auth/login" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(serverapi.AuthLoginResponse{
				Enabled:         true,
				UserCode:        "WXYZ-1234",
				VerificationURI: "https://issuer.example/activate",
				ExpiresIn:       600,
				Interval:        1,
			})
		case r.URL.Path == "/api/v1/auth/login" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(serverapi.AuthLoginStateResponse{State: serverapi.AuthLoginAuthenticated})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	return server
}

func noBrowser(t *testing.T) {
	t.Helper()

	original := authLoginNoBrowser
	authLoginNoBrowser = true

	t.Cleanup(func() { authLoginNoBrowser = original })
}

func runLogin(t *testing.T, args ...string) (stdout string, err error) {
	t.Helper()

	var commandOut string

	printed := captureStdout(t, func() {
		commandOut, _, err = runPandaCommand(t, args...)
	})

	return printed + commandOut, err
}

func runPandaCommand(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()

	var out, errOut bytes.Buffer

	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errOut)
	rootCmd.SetArgs(args)

	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)
	})

	err = rootCmd.Execute()

	return out.String(), errOut.String(), err
}

func sshOnlyEntry(t *testing.T, issuerURL, caURL string) access.Entry {
	t.Helper()

	_, jumpKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	signer, err := ssh.NewSignerFromKey(jumpKey)
	require.NoError(t, err)

	return access.Entry{
		IssuerURL: issuerURL,
		ClientID:  "people",
		SSH: &access.SSH{
			CAURL:       caURL,
			Audience:    "ssh-ca",
			Jump:        "jump@jump.example.com:2222",
			JumpHostKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))),
			Domains:     []string{"lab"},
			User:        "root",
		},
	}
}

func TestLoginWithoutInfrastructureChangesNoFiles(t *testing.T) {
	isolateKubeState(t)
	t.Setenv("KUBECONFIG", "")

	writePandaConfig(t, loginServer(t, nil).URL, "")

	stdout, err := runLogin(t, "auth", "login", "--no-browser")
	require.NoError(t, err)
	assert.Contains(t, stdout, "WXYZ-1234")
	assert.Contains(t, stdout, "https://issuer.example/activate")
	assert.Contains(t, stdout, "Authenticated.")

	home := os.Getenv("HOME")
	for _, path := range []string{
		filepath.Join(home, ".kube"),
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".config", "panda", "ssh_config"),
	} {
		assert.NoFileExists(t, path)
		assert.NoDirExists(t, path)
	}
}

func TestLoginSetsUpKubernetesAndSSHWithOneSignIn(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv("KUBECONFIG", "")
	t.Setenv(subjectTokenCommandEnv, "")

	people := newFakeKubeIssuer(t, 3600)
	ca := newFakeSSHCA(t)

	entry := sshOnlyEntry(t, people.URL, ca.URL)
	entry.Kubernetes = []access.Cluster{{Name: "eu", Server: "https://eu.kube.example.com", Audience: "kubernetes-eu"}}
	writePandaConfig(t, loginServer(t, []access.Entry{entry}).URL, "")

	stdout, err := runLogin(t, "auth", "login", "--no-browser")
	require.NoError(t, err)
	assert.Contains(t, stdout, "Authenticated.")
	assert.Contains(t, stdout, "Added 1 Kubernetes contexts")
	assert.Contains(t, stdout, "ssh_config for *.lab")
	assert.Equal(t, 1, people.deviceLogins(), "Kubernetes and SSH share one sign-in at the access list's issuer")

	home := os.Getenv("HOME")
	assert.Len(t, readTestKubeconfig(t, filepath.Join(home, ".kube", "config")).Users, 1)

	userConfig, err := os.ReadFile(filepath.Join(home, ".ssh", "config"))
	require.NoError(t, err)
	assert.Equal(t, "Include "+filepath.Join(home, ".config", "panda", "ssh_config")+"\n", string(userConfig))

	_, stderr, err := runSSHCommand(t, "cert", "web-1.lab")
	require.NoError(t, err, stderr)
	assert.Len(t, ca.signed(), 1)
	assert.Equal(t, 1, people.deviceLogins(), "ssh uses the sign-in auth login made")

	stdout, err = runLogin(t, "auth", "login", "--no-browser")
	require.NoError(t, err)
	assert.Contains(t, stdout, "already has these 1 Kubernetes contexts")
	assert.Contains(t, stdout, "already includes it first")
	assert.Equal(t, 1, people.deviceLogins(), "logging in again reuses the stored sign-in")
}

func TestLoginSignsInForSSHWithoutClusters(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv("KUBECONFIG", "")
	t.Setenv(subjectTokenCommandEnv, "")

	people := newFakeKubeIssuer(t, 3600)
	ca := newFakeSSHCA(t)
	writePandaConfig(t, loginServer(t, []access.Entry{sshOnlyEntry(t, people.URL, ca.URL)}).URL, "")

	_, err := runLogin(t, "auth", "login", "--no-browser")
	require.NoError(t, err)
	assert.Equal(t, 1, people.deviceLogins(), "ssh never has to wait on a browser")
	assert.NoDirExists(t, filepath.Join(os.Getenv("HOME"), ".kube"))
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
	noBrowser(t)

	captureStdout(t, func() {
		err := runAuthLogin(testCommand(), nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "denied")
	})
}

func TestRunAuthLoginNotEnabled(t *testing.T) {
	isolateKubeState(t)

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
