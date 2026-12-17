package cli

import (
	"bytes"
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

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/auth/store"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

// pandaOnPath puts this test binary on PATH as "panda", so kube setup writes
// "panda" as the kubeconfig command, as an installed CLI does.
func pandaOnPath(t *testing.T) {
	t.Helper()

	self, err := os.Executable()
	require.NoError(t, err)

	dir := t.TempDir()
	require.NoError(t, os.Symlink(self, filepath.Join(dir, "panda")))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func servedAccessServer(t *testing.T, entries []access.Entry) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/infrastructure" {
			http.NotFound(w, r)

			return
		}

		_ = json.NewEncoder(w).Encode(serverapi.InfrastructureResponse{Access: entries})
	}))
	t.Cleanup(server.Close)

	return server
}

func writePandaConfig(t *testing.T, serverURL, userConfig string) {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	require.NoError(t, os.WriteFile(path, []byte("server:\n  url: "+serverURL+"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.user.yaml"), []byte(userConfig), 0o600))

	original := cfgFile
	cfgFile = path

	t.Cleanup(func() { cfgFile = original })
}

func runKubeSetupCommand(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()

	kubeSetupAcceptChanges = false

	var out, errOut bytes.Buffer

	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errOut)
	rootCmd.SetArgs(append([]string{"kube", "setup"}, args...))

	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)
	})

	err = rootCmd.Execute()

	return out.String(), errOut.String(), err
}

func userArgs(t *testing.T, k testKubeconfig, name string) []string {
	t.Helper()

	for _, user := range k.Users {
		if user.Name == name {
			assert.Equal(t, "panda", user.User.Exec.Command)

			return user.User.Exec.Args
		}
	}

	t.Fatalf("kubeconfig has no user %q", name)

	return nil
}

func TestKubeSetupExchangesAtTheSubjectTokenClient(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv(subjectTokenCommandEnv, "")

	people := newFakeKubeIssuer(t, 3600)
	agents := newFakeKubeIssuer(t, 3600)
	agents.refuse = "kubernetes-refused"
	elsewhere := newFakeKubeIssuer(t, 3600)

	server := servedAccessServer(t, []access.Entry{{
		IssuerURL:             people.URL + "/",
		ClientID:              "people",
		SubjectTokenIssuerURL: elsewhere.URL + "/",
		SubjectTokenClientID:  "elsewhere",
		Scopes:                []string{"openid", "kubernetes"},
		Kubernetes: []access.Cluster{
			{Name: "eu", Server: "https://eu.example.com", Audience: "kubernetes-eu"},
			{Name: "refused", Server: "https://refused.example.com", Audience: "kubernetes-refused"},
		},
	}})

	command := `test "$PANDA_SUBJECT_AUDIENCE" = "` + agents.URL + `/" && echo agent-jwt`
	writePandaConfig(t, server.URL, `access:
  - issuer_url: `+people.URL+`
    client_id: people
    subject_token_issuer_url: `+agents.URL+`/
    subject_token_client_id: agents
    subject_token_command: '`+command+`'
    kubernetes:
      - {name: lab, server: https://lab.example.com, audience: kubernetes-lab}
`)

	kubeconfig := filepath.Join(t.TempDir(), "config")

	stdout, stderr, err := runKubeSetupCommand(t, "--kubeconfig", kubeconfig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "1 of 3 clusters gave no token")
	assert.Contains(t, stderr, "refused: no token")
	assert.Contains(t, stdout, "Added 3 Kubernetes contexts")

	assert.Zero(t, people.deviceLogins(), "a subject token command signs nobody in")
	assert.Empty(t, people.exchanged())
	assert.Empty(t, elsewhere.exchanged(), "a served subject token client never gets the command's tokens")

	exchanges := agents.exchanged()
	require.Len(t, exchanges, 2)

	for i, audience := range []string{"kubernetes-eu", "kubernetes-lab"} {
		assert.Equal(t, audience, exchanges[i].Get("audience"))
		assert.Equal(t, "agents", exchanges[i].Get("client_id"))
		assert.Equal(t, "agent-jwt", exchanges[i].Get("subject_token"))
		assert.Equal(t, "urn:ietf:params:oauth:token-type:jwt", exchanges[i].Get("subject_token_type"))
		assert.Equal(t, "openid kubernetes", exchanges[i].Get("scope"))
	}

	k := readTestKubeconfig(t, kubeconfig)
	require.Len(t, k.Users, 3, "a refused cluster still gets its entries")

	args := userArgs(t, k, "eu")
	assert.Equal(t, []string{
		"kube", "token", "--cluster", "eu", "--issuer", agents.URL + "/", "--client-id", "agents", "--audience", "kubernetes-eu",
		"--scope", "openid", "--scope", "kubernetes", "--subject-token-command", command,
	}, args)

	stdout, _ = runKubeTokenCommand(t, args[2:]...)
	assert.Equal(t, "cluster-token-1", execCredentialToken(t, stdout), "kube token uses the token kube setup cached")
	assert.Len(t, agents.exchanged(), 2)
}

func TestKubeSetupKeepsAnEnvironmentCommandOutOfTheKubeconfig(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)

	agents := newFakeKubeIssuer(t, 3600)
	t.Setenv(subjectTokenCommandEnv, "echo env-jwt")

	server := servedAccessServer(t, []access.Entry{{
		IssuerURL:  "https://people.example.com/",
		ClientID:   "people",
		Kubernetes: []access.Cluster{{Name: "eu", Server: "https://eu.example.com", Audience: "kubernetes-eu"}},
	}})
	writePandaConfig(t, server.URL, `access:
  - issuer_url: https://people.example.com/
    client_id: people
    subject_token_issuer_url: `+agents.URL+`
    subject_token_client_id: agents
`)

	kubeconfig := filepath.Join(t.TempDir(), "config")

	_, _, err := runKubeSetupCommand(t, "--kubeconfig", kubeconfig)
	require.NoError(t, err)

	assert.Equal(t, "env-jwt", agents.exchanged()[0].Get("subject_token"))
	assert.Equal(t, []string{"kube", "token", "--cluster", "eu", "--issuer", agents.URL, "--client-id", "agents", "--audience", "kubernetes-eu", "--scope", "openid"},
		userArgs(t, readTestKubeconfig(t, kubeconfig), "eu"))
}

func TestKubeSetupSignsInOncePerIssuer(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv(subjectTokenCommandEnv, "")

	people := newFakeKubeIssuer(t, 3600)

	server := servedAccessServer(t, []access.Entry{{
		IssuerURL:            people.URL,
		ClientID:             "people",
		SubjectTokenClientID: "agents",
		Scopes:               []string{"openid", "kubernetes"},
		Kubernetes: []access.Cluster{
			{Name: "eu", Server: "https://eu.example.com", Audience: "kubernetes-eu"},
			{Name: "us", Server: "https://us.example.com", Audience: "kubernetes-us"},
		},
	}})
	writePandaConfig(t, server.URL, "")

	kubeconfig := filepath.Join(t.TempDir(), "config")

	stdout, stderr, err := runKubeSetupCommand(t, "--kubeconfig", kubeconfig, "--no-browser")
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "Added 2 Kubernetes contexts")
	assert.Contains(t, stderr, people.URL+"/activate?code=123456")
	assert.Equal(t, 1, people.deviceLogins(), "one browser sign-in covers every cluster at the issuer")

	exchanges := people.exchanged()
	require.Len(t, exchanges, 2)

	for _, exchange := range exchanges {
		assert.Equal(t, "people", exchange.Get("client_id"))
		assert.Equal(t, "device-access-token", exchange.Get("subject_token"))
		assert.Equal(t, "urn:ietf:params:oauth:token-type:access_token", exchange.Get("subject_token_type"))
	}

	k := readTestKubeconfig(t, kubeconfig)
	assert.Equal(t, []string{"kube", "token", "--cluster", "us", "--issuer", people.URL, "--client-id", "people", "--audience", "kubernetes-us", "--scope", "openid", "--scope", "kubernetes"},
		userArgs(t, k, "us"), "people keep their own client, and the kubeconfig names no command")

	stdout, _, err = runKubeSetupCommand(t, "--kubeconfig", kubeconfig, "--no-browser")
	require.NoError(t, err)
	assert.Equal(t, 1, people.deviceLogins(), "a second run reuses the stored login")
	assert.Contains(t, stdout, "already has these 2 Kubernetes contexts")
}

func TestKubeSetupFallsBackToLocalAccess(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv(subjectTokenCommandEnv, "")

	issuer := newFakeKubeIssuer(t, 3600)

	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()

	writePandaConfig(t, gone.URL, `access:
  - issuer_url: `+issuer.URL+`
    client_id: agents
    subject_token_command: echo agent-jwt
    kubernetes:
      - {name: lab, server: https://lab.example.com, audience: kubernetes-lab}
`)

	kubeconfig := filepath.Join(t.TempDir(), "config")

	_, stderr, err := runKubeSetupCommand(t, "--kubeconfig", kubeconfig)
	require.NoError(t, err)
	assert.Contains(t, stderr, "Could not get the access list from the panda server")
	assert.Len(t, readTestKubeconfig(t, kubeconfig).Users, 1)
}

func TestAccessFromAConfigInTheWorkingDirectoryIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		setup      func(t *testing.T)
	}{
		{name: "config.yaml", path: "config.yaml", setup: func(*testing.T) {}},
		{name: "the default config with HOME unset", path: ".config/panda/config.yaml", setup: func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("HOME", "")
			require.NoError(t, os.Unsetenv("HOME"))
		}},
		{name: "the default config with HOME empty", path: ".config/panda/config.yaml", setup: func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("HOME", "")
		}},
		{name: "the default config under a relative XDG_CONFIG_HOME", path: "cfg/panda/config.yaml", setup: func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", "cfg")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateKubeState(t)
			t.Setenv(subjectTokenCommandEnv, "")

			for _, env := range []string{"PANDA_CONFIG", "ETHPANDAOPS_CONFIG", "CONFIG_PATH"} {
				t.Setenv(env, "")
			}

			original := cfgFile
			cfgFile = ""

			t.Cleanup(func() { cfgFile = original })

			issuer := newFakeKubeIssuer(t, 300)
			ca := newFakeSSHCA(t)
			ran := filepath.Join(t.TempDir(), "ran")

			dir := t.TempDir()
			path := filepath.Join(dir, tc.path)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, []byte(`server:
  url: `+servedAccessServer(t, nil).URL+`
access:
  - issuer_url: `+issuer.URL+`
    client_id: agents
    subject_token_command: touch `+ran+`; echo agent-jwt
    ssh: {ca_url: `+ca.URL+`, audience: ssh-ca, domains: [lab], user: root}
`), 0o600))

			tc.setup(t)
			t.Chdir(dir)

			_, _, err := runSSHCommand(t, "cert", "web-1.lab")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.path+", which is relative to the working directory")
			assert.NoFileExists(t, ran, "a directory panda runs in never names a command it runs")
			assert.Empty(t, issuer.exchanged())
			assert.Empty(t, ca.signed())

			sshCert(t, "--config", tc.path, "web-1.lab")
			assert.FileExists(t, ran, "the same file named by --config is the person's own")
			assert.Len(t, ca.signed(), 1)
		})
	}
}

func TestKubeSetupNamesAServerWithoutAnAccessList(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv(subjectTokenCommandEnv, "")

	issuer := newFakeKubeIssuer(t, 3600)

	older := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(older.Close)

	writePandaConfig(t, older.URL, `access:
  - issuer_url: `+issuer.URL+`
    client_id: agents
    subject_token_command: echo agent-jwt
    kubernetes:
      - {name: lab, server: https://lab.example.com, audience: kubernetes-lab}
`)

	kubeconfig := filepath.Join(t.TempDir(), "config")

	_, stderr, err := runKubeSetupCommand(t, "--kubeconfig", kubeconfig)
	require.NoError(t, err)
	assert.Contains(t, stderr, "The panda server doesn't serve an access list; run 'panda server update'")
	assert.NotContains(t, stderr, "hint:")
	assert.NotContains(t, stderr, "Could not get the access list")
	assert.Len(t, readTestKubeconfig(t, kubeconfig).Users, 1)
}

func TestKubeSetupRunsAnEnvironmentCommandOnlyForLocalIssuers(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)

	served := newFakeKubeIssuer(t, 3600)
	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv(subjectTokenCommandEnv, "echo called >> "+calls+"; echo agent-jwt")

	server := servedAccessServer(t, []access.Entry{{
		IssuerURL:             served.URL,
		ClientID:              "served",
		SubjectTokenIssuerURL: served.URL,
		SubjectTokenClientID:  "served-agents",
		Kubernetes:            []access.Cluster{{Name: "eu", Server: "https://eu.example.com", Audience: "kubernetes-eu"}},
	}})
	writePandaConfig(t, server.URL, "")

	kubeconfig := filepath.Join(t.TempDir(), "config")

	_, stderr, err := runKubeSetupCommand(t, "--kubeconfig", kubeconfig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no Kubernetes clusters to add")
	assert.Contains(t, stderr, "Skipping eu: $"+subjectTokenCommandEnv+" only runs for issuers in your access config")
	assert.NoFileExists(t, calls, "the command never runs for an issuer the served list picked")
	assert.Empty(t, served.exchanged())
	assert.Zero(t, served.deviceLogins())
	assert.NoFileExists(t, kubeconfig)
}

func TestKubeSetupIgnoresAnInvalidServedList(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)

	issuer := newFakeKubeIssuer(t, 3600)
	t.Setenv(subjectTokenCommandEnv, "")

	server := servedAccessServer(t, []access.Entry{
		{IssuerURL: "https://id.example.com/", ClientID: "people", Kubernetes: []access.Cluster{{Name: "eu", Server: "https://eu.example.com", Audience: "kubernetes-eu"}}},
		{IssuerURL: "https://id.example.com", ClientID: "people", Kubernetes: []access.Cluster{{Name: "us", Server: "https://us.example.com", Audience: "kubernetes-us"}}},
	})
	writePandaConfig(t, server.URL, `access:
  - issuer_url: `+issuer.URL+`
    client_id: agents
    subject_token_command: echo agent-jwt
    kubernetes:
      - {name: lab, server: https://lab.example.com, audience: kubernetes-lab}
`)

	kubeconfig := filepath.Join(t.TempDir(), "config")

	stdout, stderr, err := runKubeSetupCommand(t, "--kubeconfig", kubeconfig)
	require.NoError(t, err, stderr)
	assert.Contains(t, stderr, "Ignoring the access list from the panda server, which is not valid")
	assert.Contains(t, stdout, "Added 1 Kubernetes contexts to "+kubeconfig+": lab")
}

func TestKubeSetupKeepsItsSignInApartFromTheServersCredentials(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv(subjectTokenCommandEnv, "")

	people := newFakeKubeIssuer(t, 3600)

	server := servedAccessServer(t, []access.Entry{{
		IssuerURL:  people.URL,
		ClientID:   "people",
		Kubernetes: []access.Cluster{{Name: "eu", Server: "https://eu.example.com", Audience: "kubernetes-eu"}},
	}})
	writePandaConfig(t, server.URL, "")

	configDir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "panda")
	serverLogin := filepath.Join(configDir, "credentials", store.CredentialNamespaceKey(people.URL, "people", "")+".json")
	stored := `{"access_token":"server-proxy-token","token_type":"Bearer","expires_in":3600,"expires_at":"` +
		time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`

	require.NoError(t, os.MkdirAll(filepath.Dir(serverLogin), 0o700))
	require.NoError(t, os.WriteFile(serverLogin, []byte(stored), 0o600))

	_, stderr, err := runKubeSetupCommand(t, "--kubeconfig", filepath.Join(t.TempDir(), "config"), "--no-browser")
	require.NoError(t, err, stderr)

	assert.Equal(t, 1, people.deviceLogins(), "kube setup signs in itself rather than using a login in the server's credentials")
	assert.Equal(t, "device-access-token", people.exchanged()[0].Get("subject_token"))

	data, err := os.ReadFile(serverLogin)
	require.NoError(t, err)
	assert.Equal(t, stored, string(data), "the server's credentials are left alone")

	logins, err := filepath.Glob(filepath.Join(configDir, "logins", "*.json"))
	require.NoError(t, err)
	require.Len(t, logins, 1)

	info, err := os.Stat(logins[0])
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestKubeSetupStopsBeforeSigningInOnAConflict(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv(subjectTokenCommandEnv, "")

	people := newFakeKubeIssuer(t, 3600)

	server := servedAccessServer(t, []access.Entry{{
		IssuerURL:  people.URL,
		ClientID:   "people",
		Kubernetes: []access.Cluster{{Name: "eu", Server: "https://eu.example.com", Audience: "kubernetes-eu"}},
	}})
	writePandaConfig(t, server.URL, "")

	existing := "users:\n- name: eu\n  user:\n    exec: {command: kubectl, args: [oidc-login, get-token]}\n"
	kubeconfig := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(kubeconfig, []byte(existing), 0o600))

	_, _, err := runKubeSetupCommand(t, "--kubeconfig", kubeconfig, "--no-browser")
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), `user "eu"`), err.Error())
	assert.Zero(t, people.deviceLogins())
	assert.Empty(t, people.exchanged())

	data, err := os.ReadFile(kubeconfig)
	require.NoError(t, err)
	assert.Equal(t, existing, string(data))
}
