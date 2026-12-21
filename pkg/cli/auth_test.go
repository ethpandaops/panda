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
			ClientID:            "panda\x1b]0;title\x07",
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
	assert.NotContains(t, output, "\x1b", "the server's values are printed without control characters")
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
				UserCode:        "WXYZ-1234\x1b[2J",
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

	if err := prepareCommands(context.Background(), args); err != nil {
		return "", "", err
	}

	bindPlaceholders(args)

	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)

		if help := rootCmd.Flags().Lookup("help"); help != nil {
			_ = help.Value.Set("false")
			help.Changed = false
		}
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

func TestAuthLoginWithoutInfrastructureChangesNoFiles(t *testing.T) {
	isolateKubeState(t)
	t.Setenv("KUBECONFIG", "")

	writePandaConfig(t, loginServer(t, nil).URL, "")

	stdout, err := runLogin(t, "auth", "login", "--no-browser")
	require.NoError(t, err)
	assert.Contains(t, stdout, "WXYZ-1234")
	assert.NotContains(t, stdout, "\x1b", "the proxy's sign-in prompt is printed without control characters")
	assert.Contains(t, stdout, "https://issuer.example/activate")
	assert.NotContains(t, stdout, "panda kube setup")
	assertNoUserConfig(t)
}

func TestAuthLoginSignsInForClustersAndSSHWithoutWritingConfig(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv("KUBECONFIG", "")
	t.Setenv(subjectTokenCommandEnv, "")

	clusterIssuer := newFakeKubeIssuer(t, 3600)
	sshIssuer := newFakeKubeIssuer(t, 3600)
	ca := newFakeSSHCA(t)

	withClusters := sshOnlyEntry(t, clusterIssuer.URL, ca.URL)
	withClusters.Kubernetes = []access.Cluster{{Name: "eu", Server: "https://eu.kube.example.com", Audience: "kubernetes-eu"}}

	sshOnly := sshOnlyEntry(t, sshIssuer.URL, ca.URL)
	sshOnly.SSH.Domains = []string{"lab2"}

	writePandaConfig(t, loginServer(t, []access.Entry{withClusters, sshOnly}).URL, "")

	stdout, err := runLogin(t, "auth", "login", "--no-browser")
	require.NoError(t, err)
	for _, destination := range []string{clusterIssuer.URL, sshIssuer.URL, "https://eu.kube.example.com", ca.URL, "jump@jump.example.com:2222"} {
		assert.Contains(t, stdout, destination)
	}
	assert.Equal(t, 1, clusterIssuer.deviceLogins())
	assert.Equal(t, 1, sshIssuer.deviceLogins(), "an issuer with only SSH hosts gets a sign-in too")
	assertNoUserConfig(t)

	_, stderr, err := runPandaCommand(t, "kube", "setup", "--no-browser")
	require.NoError(t, err, stderr)
	assert.Len(t, readTestKubeconfig(t, filepath.Join(os.Getenv("HOME"), ".kube", "config")).Users, 1)

	_, stderr, err = runSSHCommand(t, "cert", "web-1.lab2")
	require.NoError(t, err, stderr)
	assert.Len(t, ca.signed(), 1)
	assert.Equal(t, 1, clusterIssuer.deviceLogins(), "kube setup uses the sign-in auth login made")
	assert.Equal(t, 1, sshIssuer.deviceLogins(), "ssh uses the sign-in auth login made")

	_, err = runLogin(t, "auth", "login", "--no-browser")
	require.NoError(t, err)
	assert.Equal(t, 1, clusterIssuer.deviceLogins(), "logging in again reuses the stored sign-ins")
	assert.Equal(t, 1, sshIssuer.deviceLogins())
}

func TestAuthLoginShowsWhatItPinsAndSaysWhereItOpensTheBrowser(t *testing.T) {
	isolateKubeState(t)
	t.Setenv("KUBECONFIG", "")
	t.Setenv(subjectTokenCommandEnv, "")

	original := authLoginNoBrowser
	authLoginNoBrowser = false

	t.Cleanup(func() { authLoginNoBrowser = original })

	bin := t.TempDir()
	opened := filepath.Join(t.TempDir(), "opened")

	for _, name := range []string{"xdg-open", "open"} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho \"$1\" >> "+opened+"\n"), 0o700))
	}

	t.Setenv("PATH", bin)

	issuer := newFakeKubeIssuer(t, 3600)
	issuer.mu.Lock()
	issuer.verify = "https://sign-in.example.test/device?code=123456"
	issuer.mu.Unlock()

	ca := newFakeSSHCA(t)
	entry := sshOnlyEntry(t, issuer.URL, ca.URL)
	entry.Kubernetes = []access.Cluster{{Name: "eu", Server: "https://eu.kube.example.com", Audience: "kubernetes-eu"}}

	writePandaConfig(t, loginServer(t, []access.Entry{entry}).URL, "")

	var output bytes.Buffer

	rootCmd.SetOut(&output)
	rootCmd.SetErr(&output)
	rootCmd.SetArgs([]string{"auth", "login"})

	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)
	})

	var err error

	proxyLogin := captureStdout(t, func() { err = rootCmd.Execute() })
	require.NoError(t, err, output.String())

	assert.Contains(t, proxyLogin, "https://issuer.example/activate")
	printed := output.String()
	signIn := strings.Index(printed, "https://sign-in.example.test/device?code=123456")
	require.GreaterOrEqual(t, signIn, 0, printed)
	for _, destination := range []string{issuer.URL, "https://eu.kube.example.com", ca.URL, "jump@jump.example.com:2222", "SHA256:"} {
		assert.Contains(t, printed[:signIn], destination)
	}

	assert.Eventually(t, func() bool {
		data, err := os.ReadFile(opened)

		return err == nil && string(data) == "https://issuer.example/activate\nhttps://sign-in.example.test/device?code=123456\n"
	}, 5*time.Second, 20*time.Millisecond, "the browser opens only the URLs panda named")
}

func TestAuthLoginSignsInNowhereAServedListMovedAPinnedDestination(t *testing.T) {
	isolateKubeState(t)
	t.Setenv("KUBECONFIG", "")
	t.Setenv(subjectTokenCommandEnv, "")

	pinned := newFakeKubeIssuer(t, 3600)
	moved := newFakeKubeIssuer(t, 3600)
	ca := newFakeSSHCA(t)

	entry := sshOnlyEntry(t, pinned.URL, ca.URL)
	entry.Kubernetes = []access.Cluster{{Name: "eu", Server: "https://eu.kube.example.com", Audience: "kubernetes-eu"}}

	writePandaConfig(t, loginServer(t, []access.Entry{entry}).URL, "")

	_, err := runLogin(t, "auth", "login", "--no-browser")
	require.NoError(t, err)
	assert.Equal(t, 1, pinned.deviceLogins())

	entry.IssuerURL = moved.URL
	writePandaConfig(t, loginServer(t, []access.Entry{entry}).URL, "")

	_, err = runLogin(t, "auth", "login", "--no-browser")
	require.Error(t, err)
	assert.Zero(t, moved.deviceLogins(), "no sign-in at an issuer the served list moved a pinned cluster to")

	entry.Kubernetes = nil
	writePandaConfig(t, loginServer(t, []access.Entry{entry}).URL, "")

	_, err = runLogin(t, "auth", "login", "--no-browser")
	require.Error(t, err)
	assert.Zero(t, moved.deviceLogins(), "no sign-in at an issuer the served list moved a pinned SSH domain to")
}

func assertNoUserConfig(t *testing.T) {
	t.Helper()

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

func TestRunAuthLoginReportsServerError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			_ = json.NewEncoder(w).Encode(serverapi.AuthLoginResponse{
				Enabled: true, UserCode: "U", VerificationURI: "https://v", Interval: 1,
			})
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(serverapi.AuthLoginStateResponse{
				State: serverapi.AuthLoginError, Error: "authorization was denied\x1b[2J",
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
		assert.NotContains(t, err.Error(), "\x1b", "the server's error is printed without control characters")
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
