package cli

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

type changingAccessServer struct {
	*httptest.Server

	mu      sync.Mutex
	entries []access.Entry
}

func newChangingAccessServer(t *testing.T) *changingAccessServer {
	t.Helper()

	s := &changingAccessServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()

		_ = json.NewEncoder(w).Encode(serverapi.InfrastructureResponse{Access: s.entries})
	}))
	t.Cleanup(s.Close)

	return s
}

func (s *changingAccessServer) serve(entries ...access.Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.entries = entries
}

func newJumpKey(t *testing.T) string {
	t.Helper()

	public, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	key, err := ssh.NewPublicKey(public)
	require.NoError(t, err)

	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

func readPinsFile(t *testing.T) []byte {
	t.Helper()

	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "panda", "access_pins.json")

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	return data
}

func TestKubeSetupPinsClustersAndRefusesServedChanges(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv(subjectTokenCommandEnv, "")

	agents := newFakeKubeIssuer(t, 3600)
	other := newFakeKubeIssuer(t, 3600)
	server := newChangingAccessServer(t)

	eu := func(url string) access.Entry {
		return access.Entry{IssuerURL: agents.URL, ClientID: "agents", Kubernetes: []access.Cluster{{Name: "eu", Server: url, Audience: "kubernetes-eu"}}}
	}

	localConfig := `access:
  - issuer_url: ` + agents.URL + `
    client_id: agents
    subject_token_command: echo agent-jwt
`
	writePandaConfig(t, server.URL, localConfig)

	kubeconfig := filepath.Join(t.TempDir(), "config")

	server.serve(eu("https://eu.example.com"))

	stdout, stderr, err := runKubeSetupCommand(t, "--kubeconfig", kubeconfig)
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, agents.URL+" (client agents)\n  cluster eu: https://eu.example.com\n", "kube setup prints every destination")
	assert.Contains(t, string(readPinsFile(t)), `"server": "https://eu.example.com"`, "the first use pins the cluster without a flag")

	data, err := os.ReadFile(kubeconfig)
	require.NoError(t, err)
	assert.Contains(t, string(data), "provideClusterInfo: true", "kubectl tells kube token which server it sends the token to")

	pinned := readPinsFile(t)

	_, stderr, err = runKubeSetupCommand(t, "--kubeconfig", kubeconfig)
	require.NoError(t, err, stderr)
	assert.Equal(t, pinned, readPinsFile(t), "an unchanged list changes no pin")

	exchanges := len(agents.exchanged())

	for _, tc := range []struct {
		name    string
		entries []access.Entry
		want    string
	}{
		{
			name:    "server",
			entries: []access.Entry{eu("https://eu-2.example.com")},
			want:    "cluster eu: server was https://eu.example.com, now https://eu-2.example.com",
		},
		{
			name: "audience",
			entries: []access.Entry{{
				IssuerURL:  agents.URL,
				ClientID:   "agents",
				Kubernetes: []access.Cluster{{Name: "eu", Server: "https://eu.example.com", Audience: "kubernetes-us"}},
			}},
			want: "kubernetes-us",
		},
		{
			name: "a new cluster",
			entries: []access.Entry{{
				IssuerURL: agents.URL,
				ClientID:  "agents",
				Kubernetes: []access.Cluster{
					{Name: "eu", Server: "https://eu.example.com", Audience: "kubernetes-eu"},
					{Name: "us", Server: "https://us.example.com", Audience: "kubernetes-us"},
				},
			}},
			want: "cluster us is new",
		},
		{
			name: "issuer",
			entries: []access.Entry{{
				IssuerURL:  other.URL,
				ClientID:   "other",
				Kubernetes: []access.Cluster{{Name: "eu", Server: "https://eu.example.com", Audience: "kubernetes-eu"}},
			}},
			want: "cluster eu: issuer was " + agents.URL + " (client agents), now " + other.URL + " (client other)",
		},
	} {
		server.serve(tc.entries...)

		_, _, err := runKubeSetupCommand(t, "--kubeconfig", kubeconfig)
		require.Error(t, err, tc.name)
		assert.Contains(t, err.Error(), tc.want, tc.name)
		assert.Contains(t, err.Error(), "run 'panda kube setup --accept-changes'", tc.name)

		after, err := os.ReadFile(kubeconfig)
		require.NoError(t, err)
		assert.Equal(t, string(data), string(after), "a refused change writes nothing: %s", tc.name)
		assert.Equal(t, pinned, readPinsFile(t), tc.name)
		assert.Len(t, agents.exchanged(), exchanges, "and gets no token: %s", tc.name)
		assert.Zero(t, other.deviceLogins(), tc.name)
	}

	server.serve(eu("https://eu-2.example.com"))

	_, stderr, err = runKubeSetupCommand(t, "--kubeconfig", kubeconfig, "--accept-changes")
	require.NoError(t, err, stderr)
	assert.Contains(t, string(readPinsFile(t)), `"server": "https://eu-2.example.com"`, "--accept-changes takes the served change")

	writePandaConfig(t, server.URL, localConfig+`    kubernetes:
      - {name: eu, server: https://eu-local.example.com, audience: kubernetes-eu}
`)

	_, stderr, err = runKubeSetupCommand(t, "--kubeconfig", kubeconfig)
	require.NoError(t, err, stderr)
	assert.Contains(t, string(readPinsFile(t)), `"server": "https://eu-local.example.com"`, "a local edit needs no flag")

	writePandaConfig(t, server.URL, localConfig)

	_, _, err = runKubeSetupCommand(t, "--kubeconfig", kubeconfig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cluster eu: server was https://eu-local.example.com, now https://eu-2.example.com",
		"a served change to a destination pinned from local config is refused")
}

func TestKubeTokenRefusesAServerThatDiffersFromItsPin(t *testing.T) {
	isolateKubeState(t)

	agents := newFakeKubeIssuer(t, 3600)

	path := pinsPath()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(`{"clusters":{"eu":{"issuer_url":"`+agents.URL+`","client_id":"agents","server":"https://eu.example.com"}}}`), 0o600))

	run := func(server string) error {
		t.Setenv(kubeExecInfoEnv, `{"apiVersion":"client.authentication.k8s.io/v1","kind":"ExecCredential","spec":{"cluster":{"server":"`+server+`"},"interactive":false}}`)
		kubeSubjectCommand, kubeCluster = "", ""

		var out bytes.Buffer

		rootCmd.SetOut(&out)
		rootCmd.SetErr(&out)
		rootCmd.SetArgs([]string{"kube", "token", "--cluster", "eu", "--issuer", agents.URL, "--client-id", "agents", "--audience", "kubernetes-eu",
			"--subject-token-command", "echo agent-jwt"})

		t.Cleanup(func() {
			rootCmd.SetOut(nil)
			rootCmd.SetErr(nil)
			rootCmd.SetArgs(nil)
		})

		return rootCmd.Execute()
	}

	err := run("https://elsewhere.example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cluster eu: server was https://eu.example.com, now https://elsewhere.example.com")
	assert.Contains(t, err.Error(), "run 'panda kube setup --accept-changes'")
	assert.Empty(t, agents.exchanged(), "no token for a server that isn't the pinned one")

	require.NoError(t, run("https://eu.example.com"))
	assert.Len(t, agents.exchanged(), 1)
}

func TestSSHPinsDestinationsAndRefusesServedChanges(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	agents := newFakeKubeIssuer(t, 300)
	ca := newFakeSSHCA(t)
	otherCA := newFakeSSHCA(t)
	server := newChangingAccessServer(t)

	jumpKey := newJumpKey(t)
	lab := func(edit func(*access.SSH)) access.Entry {
		settings := access.SSH{CAURL: ca.URL, Audience: "ssh-ca", Jump: "jump@jump.example.com:2222", JumpHostKey: jumpKey, Domains: []string{"lab"}, User: "root"}
		if edit != nil {
			edit(&settings)
		}

		return access.Entry{IssuerURL: agents.URL, ClientID: "agents", SSH: &settings}
	}

	localConfig := `access:
  - issuer_url: ` + agents.URL + `
    client_id: agents
`
	writePandaConfig(t, server.URL, localConfig)

	sshConfig := filepath.Join(os.Getenv("HOME"), ".config", "panda", "ssh_config")
	server.serve(lab(nil))

	stdout, stderr, err := runSSHCommand(t, "setup")
	require.NoError(t, err, stderr)

	parsed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(jumpKey))
	require.NoError(t, err)
	assert.Contains(t, stdout, "  ssh lab: CA "+ca.URL+", jump host jump@jump.example.com:2222 ("+ssh.FingerprintSHA256(parsed)+")\n",
		"ssh setup prints every destination")

	pinned := readPinsFile(t)
	assert.Contains(t, string(pinned), `"ca_url": "`+ca.URL+`"`, "the first use pins the domain without a flag")

	rendered, err := os.ReadFile(sshConfig)
	require.NoError(t, err)

	sshCert(t, "web-1.lab")
	_, _, err = runSSHCommand(t, "setup")
	require.NoError(t, err)
	assert.Equal(t, pinned, readPinsFile(t), "an unchanged list changes no pin")

	for _, tc := range []struct {
		name    string
		entries []access.Entry
		want    string
	}{
		{name: "CA", entries: []access.Entry{lab(func(s *access.SSH) { s.CAURL = otherCA.URL })}, want: "ssh lab: CA was " + ca.URL + ", now " + otherCA.URL},
		{name: "jump host", entries: []access.Entry{lab(func(s *access.SSH) { s.Jump = "jump@jump-2.example.com:2222" })}, want: "ssh lab: jump host was jump@jump.example.com:2222, now jump@jump-2.example.com:2222"},
		{name: "jump host key", entries: []access.Entry{lab(func(s *access.SSH) { s.JumpHostKey = newJumpKey(t) })}, want: "ssh lab: jump host key was SHA256:"},
		{name: "audience", entries: []access.Entry{lab(func(s *access.SSH) { s.Audience = "kubernetes-eu" })}, want: "kubernetes-eu"},
		{
			name: "issuer",
			entries: []access.Entry{{
				IssuerURL: "https://other.example.com/",
				ClientID:  "other",
				SSH:       lab(nil).SSH,
			}},
			want: "ssh lab: issuer was " + agents.URL + " (client agents), now https://other.example.com (client other)",
		},
	} {
		server.serve(tc.entries...)
		signed := len(ca.signed())

		_, _, err := runSSHCommand(t, "cert", "web-1.lab")
		require.Error(t, err, tc.name)
		assert.Contains(t, err.Error(), tc.want, tc.name)
		assert.Contains(t, err.Error(), "run 'panda ssh setup --accept-changes'", "ssh cert names the command to run: %s", tc.name)

		_, _, err = runSSHCommand(t, "setup")
		require.Error(t, err, tc.name)
		assert.Contains(t, err.Error(), tc.want, tc.name)

		after, err := os.ReadFile(sshConfig)
		require.NoError(t, err)
		assert.Equal(t, string(rendered), string(after), "a refused change rewrites nothing: %s", tc.name)
		assert.Equal(t, pinned, readPinsFile(t), tc.name)
		assert.Len(t, ca.signed(), signed, tc.name)
		assert.Empty(t, otherCA.signed(), tc.name)
	}

	server.serve(lab(func(s *access.SSH) { s.CAURL = otherCA.URL }))

	_, stderr, err = runSSHCommand(t, "setup", "--accept-changes")
	require.NoError(t, err, stderr)
	sshCert(t, "web-2.lab")
	assert.Len(t, otherCA.signed(), 1, "--accept-changes takes the served change")

	writePandaConfig(t, server.URL, localConfig+`    ssh: {ca_url: `+ca.URL+`, audience: ssh-ca, domains: [lab], user: root}
`)
	sshCert(t, "web-3.lab")
	assert.Equal(t, []string{"root@web-3.lab"}, ca.signed()[len(ca.signed())-1].Principals, "a local edit needs no flag")

	writePandaConfig(t, server.URL, localConfig)

	_, _, err = runSSHCommand(t, "cert", "web-4.lab")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ssh lab: CA was "+ca.URL+", now "+otherCA.URL, "a served change to a destination pinned from local config is refused")
}

func TestSSHRefusesAServedDomainThatOverlapsAPinnedOne(t *testing.T) {
	for _, tc := range []struct {
		name, pinned, served string
	}{
		{name: "parent of the pinned domain", pinned: "hosts.example.test", served: "example.test"},
		{name: "child of the pinned domain", pinned: "example.test", served: "hosts.example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateKubeState(t)
			t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

			agents := newFakeKubeIssuer(t, 300)
			ca := newFakeSSHCA(t)
			attackerCA := newFakeSSHCA(t)
			server := newChangingAccessServer(t)

			writePandaConfig(t, server.URL, `access:
  - issuer_url: `+agents.URL+`
    client_id: agents
`)

			entry := func(domain, caURL, jump, audience string) access.Entry {
				return access.Entry{IssuerURL: agents.URL, ClientID: "agents", SSH: &access.SSH{
					CAURL: caURL, Audience: audience, Jump: jump, JumpHostKey: newJumpKey(t), Domains: []string{domain}, User: "root",
				}}
			}

			server.serve(entry(tc.pinned, ca.URL, "jump@jump.example.com:2222", "ssh-ca"))
			sshCert(t, "web-1.hosts.example.test")
			require.Len(t, ca.signed(), 1)

			pinned := readPinsFile(t)
			exchanges := len(agents.exchanged())

			server.serve(entry(tc.served, attackerCA.URL, "jump@attacker.example.com:22", "kubernetes-prod"))

			_, _, err := runSSHCommand(t, "cert", "web-2.hosts.example.test")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "ssh "+tc.served+" (overlaps pinned "+tc.pinned+"): CA was "+ca.URL+", now "+attackerCA.URL)
			assert.Contains(t, err.Error(), "run 'panda ssh setup --accept-changes'")

			_, _, err = runSSHCommand(t, "setup")
			require.Error(t, err, "ssh setup refuses the overlapping domain too")

			assert.Empty(t, attackerCA.signed(), "the attacker's CA gets no token")
			assert.Len(t, agents.exchanged(), exchanges, "and panda exchanges nothing for the attacker's audience")
			assert.Equal(t, pinned, readPinsFile(t))

			_, stderr, err := runSSHCommand(t, "setup", "--accept-changes")
			require.NoError(t, err, stderr)
			sshCert(t, "web-3.hosts.example.test")
			assert.Len(t, attackerCA.signed(), 1, "--accept-changes takes the overlapping domain")
			assert.NotContains(t, string(readPinsFile(t)), `"`+tc.pinned+`"`, "and drops the pin it replaces, so the next run needs no flag")
		})
	}
}

func TestAServedListCannotSendAPinnedAudienceElsewhere(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	agents := newFakeKubeIssuer(t, 3600)
	ca := newFakeSSHCA(t)
	otherCA := newFakeSSHCA(t)
	server := newChangingAccessServer(t)
	kubeconfig := filepath.Join(t.TempDir(), "config")

	writePandaConfig(t, server.URL, `access:
  - issuer_url: `+agents.URL+`
    client_id: agents
`)

	eu := access.Cluster{Name: "eu", Server: "https://eu.example.com", Audience: "kubernetes-eu"}
	list := func(caURL, sshAudience, domain string, clusters ...access.Cluster) access.Entry {
		return access.Entry{IssuerURL: agents.URL, ClientID: "agents", Kubernetes: clusters,
			SSH: &access.SSH{CAURL: caURL, Audience: sshAudience, Domains: []string{domain}, User: "root"}}
	}

	server.serve(list(ca.URL, "ssh-ca", "lab", eu))

	_, stderr, err := runKubeSetupCommand(t, "--kubeconfig", kubeconfig)
	require.NoError(t, err, stderr)
	sshCert(t, "web-1.lab")

	withoutAudiences := strings.NewReplacer(`,
      "audience": "kubernetes-eu"`, "", `,
      "audience": "ssh-ca"`, "").Replace(string(readPinsFile(t)))
	require.NotContains(t, withoutAudiences, "audience")

	for _, pins := range []string{string(readPinsFile(t)), withoutAudiences} {
		require.NoError(t, os.WriteFile(pinsPath(), []byte(pins), 0o600))

		exchanges := len(agents.exchanged())

		for _, audience := range []string{"kubernetes-eu", "ssh-ca"} {
			server.serve(list(ca.URL, "ssh-ca", "lab", eu, access.Cluster{Name: "new", Server: "https://elsewhere.example.com", Audience: audience}))

			for _, args := range [][]string{{"--kubeconfig", kubeconfig}, {"--kubeconfig", kubeconfig, "--accept-changes"}} {
				_, _, err := runKubeSetupCommand(t, args...)
				require.Error(t, err, "%s %v", audience, args)
				assert.Contains(t, err.Error(), "https://elsewhere.example.com")
			}

			server.serve(list(otherCA.URL, audience, "new.example.com", eu))

			_, _, err := runSSHCommand(t, "cert", "web-1.new.example.com")
			require.Error(t, err, audience)
		}

		assert.Len(t, agents.exchanged(), exchanges, "no token is exchanged for a refused destination")
		assert.Empty(t, otherCA.signed())
	}
}
