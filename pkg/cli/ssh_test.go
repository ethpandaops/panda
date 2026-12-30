package cli

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/sshaccess"
	"github.com/ethpandaops/panda/pkg/sshaccess/sshtest"
)

func serveSSHAccess(t *testing.T, issuerURL string, ca *sshtest.CA) ssh.PublicKey {
	t.Helper()

	jumpPublic, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	jumpKey, err := ssh.NewPublicKey(jumpPublic)
	require.NoError(t, err)

	server := servedAccessServer(t, []access.Entry{{
		IssuerURL:            issuerURL,
		ClientID:             "people",
		SubjectTokenClientID: "agents",
		SSH: &access.SSH{
			CAURL:       ca.URL,
			Audience:    "ssh-ca",
			Jump:        "jump@jump.example.com:2222",
			JumpHostKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(jumpKey))),
			Domains:     []string{"lab"},
			User:        "root",
			Lifetime:    "5m",
		},
	}})
	writePandaConfig(t, server.URL, `access:
  - issuer_url: `+issuerURL+`
    client_id: people
    subject_token_client_id: agents
`)

	return jumpKey
}

func runSSHCommand(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()

	sshLogin, sshLifetime, sshSetupConfig, sshSetupAcceptChanges, sshTTY = "", "", "", false, false

	var out, errOut bytes.Buffer

	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errOut)
	rootCmd.SetArgs(append([]string{"ssh"}, args...))

	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)
	})

	err = rootCmd.Execute()

	return out.String(), errOut.String(), err
}

func sshCert(t *testing.T, args ...string) string {
	t.Helper()

	stdout, stderr, err := runSSHCommand(t, append([]string{"cert"}, args...)...)
	require.NoError(t, err, stderr)

	return strings.TrimSpace(stdout)
}

func readSSHCert(t *testing.T, path string) *ssh.Certificate {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	parsed, _, _, _, err := ssh.ParseAuthorizedKey(data)
	require.NoError(t, err)

	cert, ok := parsed.(*ssh.Certificate)
	require.True(t, ok, "%s holds no certificate", path)

	return cert
}

func TestSSHCertSignsOnceUntilThirtySecondsBeforeExpiry(t *testing.T) {
	isolateKubeState(t)

	agents := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	serveSSHAccess(t, agents.URL, ca)
	t.Setenv(subjectTokenCommandEnv, `test "$PANDA_SUBJECT_AUDIENCE" = "`+agents.URL+`" && echo agent-jwt`)

	ca.Set(20*time.Second, 0, "")
	key := sshCert(t, "web-1.lab")

	assert.Equal(t, "root@web-1.lab", filepath.Base(key))

	info, err := os.Stat(key)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	keyData, err := os.ReadFile(key)
	require.NoError(t, err)

	signer, err := ssh.ParsePrivateKey(keyData)
	require.NoError(t, err)
	assert.Equal(t, ssh.KeyAlgoED25519, signer.PublicKey().Type())

	cert := readSSHCert(t, key+"-cert.pub")
	assert.Equal(t, []string{"root@web-1.lab"}, cert.ValidPrincipals)
	assert.Equal(t, signer.PublicKey().Marshal(), cert.Key.Marshal())

	exchanges := agents.exchanged()
	require.Len(t, exchanges, 1)
	assert.Equal(t, "agents", exchanges[0].Get("client_id"))
	assert.Equal(t, "ssh-ca", exchanges[0].Get("audience"))
	assert.Equal(t, "agent-jwt", exchanges[0].Get("subject_token"))
	assert.Equal(t, "urn:ietf:params:oauth:token-type:jwt", exchanges[0].Get("subject_token_type"))

	requests := ca.Signed()
	require.Len(t, requests, 1)
	assert.Equal(t, sshaccess.SignRequest{
		PublicKey:   signer.PublicKey().Marshal(),
		OTT:         "cluster-token-1",
		CertType:    "user",
		Principals:  []string{"root@web-1.lab"},
		ValidBefore: "5m",
	}, requests[0])

	sshCert(t, "web-1.lab")
	assert.Len(t, ca.Signed(), 2, "a certificate with less than 30 seconds left is signed again")

	ca.Set(5*time.Minute, 0, "")
	sshCert(t, "web-1.lab")
	assert.Equal(t, key, sshCert(t, "web-1.lab"))
	assert.Len(t, ca.Signed(), 3, "a certificate with more than 30 seconds left is reused")
	assert.Len(t, agents.exchanged(), 3, "a reused certificate needs no token")

	ca.Set(-time.Minute, 0, "")
	expired := sshCert(t, "-l", "admin", "web-1.lab")
	assert.Equal(t, "admin@web-1.lab", filepath.Base(expired))
	assert.Equal(t, []string{"admin@web-1.lab"}, ca.Signed()[3].Principals)

	ca.Set(5*time.Minute, 0, "")
	sshCert(t, "--lifetime", "2m", "db-1.lab")
	assert.Equal(t, "2m", ca.Signed()[4].ValidBefore)
	assert.NoFileExists(t, expired, "signing deletes expired neighbours")
	assert.NoFileExists(t, expired+"-cert.pub")
	assert.FileExists(t, key+"-cert.pub", "and keeps valid ones")
}

func TestSSHCertExchangesThePeopleLogin(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "")
	t.Setenv("PATH", t.TempDir())

	people := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	serveSSHAccess(t, people.URL, ca)

	_, stderr, err := runSSHCommand(t, "cert", "web-1.lab")
	require.NoError(t, err, stderr)
	assert.Contains(t, stderr, people.URL+"/activate?code=123456")

	sshCert(t, "-l", "admin", "web-1.lab")
	assert.Equal(t, 1, people.deviceLogins(), "a second principal reuses the stored login")

	exchanges := people.exchanged()
	require.Len(t, exchanges, 2)

	for _, exchange := range exchanges {
		assert.Equal(t, "people", exchange.Get("client_id"))
		assert.Equal(t, "ssh-ca", exchange.Get("audience"))
		assert.Equal(t, "device-access-token", exchange.Get("subject_token"))
		assert.Equal(t, "urn:ietf:params:oauth:token-type:access_token", exchange.Get("subject_token_type"))
	}

	assert.Equal(t, "cluster-token-2", ca.Signed()[1].OTT)
}

func TestSSHCertReportsWhatTheCARefused(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		principal string
		want      string
	}{
		{name: "token", status: http.StatusUnauthorized, want: "rejected the token: refused by the test CA"},
		{name: "policy", status: http.StatusForbidden, want: "refused a certificate for root@web-1.lab valid for 5m: refused by the test CA"},
		{name: "principal", principal: "root@web-2.lab", want: "something other than a user certificate for this key and root@web-1.lab"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateKubeState(t)

			agents := newFakeKubeIssuer(t, 300)
			ca := sshtest.NewCA(t)
			serveSSHAccess(t, agents.URL, ca)
			t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

			ca.Set(5*time.Minute, tc.status, tc.principal)

			_, _, err := runSSHCommand(t, "cert", "web-1.lab")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)

			dir, err := sshCacheDir(ca.URL)
			require.NoError(t, err)
			assert.NoFileExists(t, filepath.Join(dir, "root@web-1.lab"))
		})
	}
}

func TestSSHCertWritesThePinnedJumpHostKeyForPlainSSH(t *testing.T) {
	isolateKubeState(t)

	agents := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	jumpKey := serveSSHAccess(t, agents.URL, ca)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	stdout, stderr, err := runSSHCommand(t, "cert", "web-1.lab")
	require.NoError(t, err, stderr)

	key := strings.TrimSpace(stdout)
	assert.Equal(t, "root@web-1.lab", filepath.Base(key))
	assert.Equal(t, []string{"root@web-1.lab"}, readSSHCert(t, key+"-cert.pub").ValidPrincipals)

	pinned, err := os.ReadFile(filepath.Join(filepath.Dir(key), "jump_known_hosts"))
	require.NoError(t, err)
	assert.Equal(t, "[jump.example.com]:2222 "+string(ssh.MarshalAuthorizedKey(jumpKey)), string(pinned))

	_, _, err = runSSHCommand(t, "cert", "web-1.elsewhere")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no access entry handles web-1.elsewhere; SSH domains: lab")
}

func TestSSHRunsAnEnvironmentCommandOnlyForLocalIssuers(t *testing.T) {
	isolateKubeState(t)

	served := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv(subjectTokenCommandEnv, "echo called >> "+calls+"; echo agent-jwt")

	server := servedAccessServer(t, []access.Entry{{
		IssuerURL:            served.URL,
		ClientID:             "served",
		SubjectTokenClientID: "served-agents",
		SSH:                  &access.SSH{CAURL: ca.URL, Audience: "ssh-ca", Domains: []string{"lab"}, User: "root"},
	}})
	writePandaConfig(t, server.URL, "")

	_, _, err := runSSHCommand(t, "cert", "web-1.lab")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only runs for issuers in your access config")
	assert.NoFileExists(t, calls)
	assert.Empty(t, served.exchanged())
	assert.Empty(t, ca.Signed())
}

func TestSSHPrefersTheLocalEntryForADomain(t *testing.T) {
	isolateKubeState(t)

	agents := newFakeKubeIssuer(t, 300)
	servedCA := sshtest.NewCA(t)
	localCA := sshtest.NewCA(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	server := servedAccessServer(t, []access.Entry{{
		IssuerURL: "https://id.example.com/",
		ClientID:  "people",
		SSH:       &access.SSH{CAURL: servedCA.URL, Audience: "ssh-ca", Domains: []string{"eu.lab"}, User: "root"},
	}})
	writePandaConfig(t, server.URL, `access:
  - issuer_url: `+agents.URL+`
    client_id: agents
    ssh: {ca_url: `+localCA.URL+`, audience: ssh-ca, domains: [lab], user: root}
`)

	sshCert(t, "web-1.lab")
	sshCert(t, "web-1.eu.lab")

	assert.Len(t, localCA.Signed(), 2)
	assert.Empty(t, servedCA.Signed(), "a served entry never handles a domain that local config names")
}

func TestSSHRefusesAccountsAndHostsThatAreNotNames(t *testing.T) {
	isolateKubeState(t)

	agents := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	serveSSHAccess(t, agents.URL, ca)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	for _, args := range [][]string{
		{"x;id@web-1.lab"},
		{"../../escape@web-1.lab"},
		{"-l", "-oProxyCommand=id", "web-1.lab"},
		{"-l", "root\nHost *", "web-1.lab"},
		{"root@web-1.lab/../../escape"},
		{"root@web-1.lab;id"},
		{"root@*.lab"},
	} {
		_, _, err := runSSHCommand(t, append([]string{"cert"}, args...)...)
		require.Error(t, err, "%q", args)
		assert.Contains(t, err.Error(), "is not a", "%q", args)
	}

	assert.Empty(t, ca.Signed())
	assert.Empty(t, agents.exchanged())
}

func TestSSHSetupWritesNothingForServedSSHSettingsThatAreNotNames(t *testing.T) {
	isolateKubeState(t)

	for _, ssh := range []access.SSH{
		{User: "root\nHost *\n  ProxyCommand id"},
		{User: "$(id)"},
		{Domains: []string{`lab" exec "id`}},
		{Domains: []string{"com"}, Jump: "jump.example.com\nMatch exec id"},
	} {
		ssh.CAURL, ssh.Audience = "https://ca.example.com", "ssh-ca"
		if len(ssh.Domains) == 0 {
			ssh.Domains = []string{"lab"}
		}

		server := servedAccessServer(t, []access.Entry{{IssuerURL: "https://id.example.com/", ClientID: "people", SSH: &ssh}})
		writePandaConfig(t, server.URL, "")

		_, _, err := runSSHCommand(t, "setup")
		require.Error(t, err)

		assert.NoFileExists(t, filepath.Join(os.Getenv("HOME"), ".config", "panda", "ssh_config"))
		assert.NoFileExists(t, filepath.Join(os.Getenv("HOME"), ".ssh", "config"))
	}
}

func TestSSHSetupIncludesPandasConfigFirst(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)

	ca := sshtest.NewCA(t)
	serveSSHAccess(t, "https://id.example.com/", ca)

	home := os.Getenv("HOME")
	pandaConfig := filepath.Join(home, ".config", "panda", "ssh_config")
	userConfig := filepath.Join(home, ".ssh", "config")

	require.NoError(t, os.MkdirAll(filepath.Dir(userConfig), 0o700))
	require.NoError(t, os.WriteFile(userConfig, []byte("Host old\n  User me\n\nInclude "+pandaConfig+"\n"), 0o600))

	stdout, stderr, err := runSSHCommand(t, "setup")
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "Wrote "+pandaConfig+" for *.lab")

	dir, err := sshCacheDir(ca.URL)
	require.NoError(t, err)

	rendered, err := os.ReadFile(pandaConfig)
	require.NoError(t, err)
	assert.Equal(t, `# Written by 'panda ssh setup', which replaces this file when it runs again.

Host *.lab
  User root
Match host "*.lab" exec "panda --config `+cfgFile+` ssh cert -- '%r@%h'"
  IdentityFile `+dir+`/%r@%h
  CertificateFile `+dir+`/%r@%h-cert.pub
  IdentitiesOnly yes
  StrictHostKeyChecking accept-new
  UserKnownHostsFile `+home+`/.config/panda/ssh_known_hosts
  ProxyCommand ssh -W %h:%p -p 2222 -i `+dir+`/%r@%h -o CertificateFile=`+dir+`/%r@%h-cert.pub -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=`+dir+`/jump_known_hosts -o GlobalKnownHostsFile=/dev/null jump@jump.example.com
`, string(rendered))

	want := "Include " + pandaConfig + "\nHost old\n  User me\n\n"

	data, err := os.ReadFile(userConfig)
	require.NoError(t, err)
	assert.Equal(t, want, string(data), "the include moves to the first line and the rest stays")

	stdout, _, err = runSSHCommand(t, "setup")
	require.NoError(t, err)
	assert.Contains(t, stdout, "is up to date")
	assert.Contains(t, stdout, "already includes it first")

	data, err = os.ReadFile(userConfig)
	require.NoError(t, err)
	assert.Equal(t, want, string(data))
}

func TestSSHCertSignsOnceForParallelRuns(t *testing.T) {
	isolateKubeState(t)

	agents := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)

	target := &sshTarget{
		Target:  sshaccess.Target{User: "root", Host: "web-1.lab", SSH: access.SSH{CAURL: ca.URL, Audience: "ssh-ca"}},
		session: &session{issuer: agents.URL, clientID: "agents", scopes: []string{"openid"}, subjectCommand: "echo agent-jwt", prompt: io.Discard},
	}

	var wg sync.WaitGroup

	for range 5 {
		wg.Go(func() {
			_, err := target.ensureCertificate(t.Context())
			assert.NoError(t, err)
		})
	}

	wg.Wait()

	assert.Len(t, ca.Signed(), 1)
	assert.Len(t, agents.exchanged(), 1)
}

func TestSSHCertReusesACertificateOnlyForTheSameSignInWhileValid(t *testing.T) {
	isolateKubeState(t)

	agents := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	serveSSHAccess(t, agents.URL, ca)

	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")
	key := sshCert(t, "web-1.lab")
	assert.Equal(t, key, sshCert(t, "web-1.lab"))
	assert.Len(t, ca.Signed(), 1)

	t.Setenv(subjectTokenCommandEnv, "echo other-agent-jwt")
	assert.Equal(t, key, sshCert(t, "web-1.lab"))
	assert.Len(t, ca.Signed(), 2, "a certificate signed for another token source is not reused")

	ca.SetValidAfter(time.Hour)

	sshCert(t, "web-1.lab")
	assert.Len(t, ca.Signed(), 2, "the other source's certificate is reused by that source")

	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")
	sshCert(t, "web-1.lab")
	sshCert(t, "web-1.lab")
	assert.Len(t, ca.Signed(), 4, "a certificate that is not valid yet is not reused")
}

func TestSSHCertNeitherFollowsCARedirectsNorPrintsControlCharacters(t *testing.T) {
	agents := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		want    string
	}{
		{
			name: "redirect",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, ca.URL+"/1.0/ssh/sign", http.StatusTemporaryRedirect)
			},
			want: "returned status 307",
		},
		{
			name: "control characters",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"refused\u001b]0;title\u0007 by policy"}`))
			},
			want: "refused]0;title by policy",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateKubeState(t)

			front := httptest.NewServer(tc.handler)
			t.Cleanup(front.Close)

			serveSSHAccess(t, agents.URL, &sshtest.CA{Server: front})

			_, _, err := runSSHCommand(t, "cert", "web-1.lab")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.NotContains(t, err.Error(), "\x1b")
			assert.NotContains(t, err.Error(), "\x07")
		})
	}

	assert.Empty(t, ca.Signed(), "the CA a redirect names never gets the token")
}

func TestSignInOpensOnlyHTTPSURLs(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "")

	bin := t.TempDir()
	opened := filepath.Join(t.TempDir(), "opened")

	for _, name := range []string{"xdg-open", "open"} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho \"$1\" >> "+opened+"\n"), 0o700))
	}

	t.Setenv("PATH", bin)

	people := newFakeKubeIssuer(t, 300)
	people.mu.Lock()
	people.verify = "file:///etc/passwd\x1b[2J"
	people.mu.Unlock()

	serveSSHAccess(t, people.URL, sshtest.NewCA(t))

	_, stderr, err := runSSHCommand(t, "cert", "web-1.lab")
	require.NoError(t, err, stderr)
	assert.Contains(t, stderr, "Open file:///etc/passwd[2J and confirm the code 123456")
	assert.NotContains(t, stderr, "\x1b")
	assert.Never(t, func() bool {
		_, err := os.Stat(opened)

		return err == nil
	}, 500*time.Millisecond, 20*time.Millisecond, "panda opened a sign-in URL that isn't https")
}
