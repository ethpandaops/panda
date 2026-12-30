package cli

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/sshaccess"
	"github.com/ethpandaops/panda/pkg/sshaccess/sshtest"
)

func runPandaSSH(t *testing.T, destination, command string) (int, string, error) {
	t.Helper()

	sshLogin, sshLifetime = "", ""
	ctx := context.Background()

	target, err := resolveSSHTarget(ctx, io.Discard, destination)
	if err != nil {
		return 0, "", err
	}

	files, err := target.ensureCertificate(ctx)
	if err != nil {
		return 0, "", err
	}

	var stdout bytes.Buffer

	code, err := target.run(ctx, files, command, false, strings.NewReader(""), &stdout, io.Discard)

	return code, stdout.String(), err
}

func TestSSHRunsCommandsThroughThePinnedJumpHost(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	agents := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	network := sshtest.NewNetwork(t, ca.Key, "web-1.lab", "web-2.lab")

	entry := network.Entry(agents.URL, ca.URL)
	entry.SSH.Lifetime = "1h"
	serveAgentSSHEntry(t, entry)

	stdout, stderr, err := runSSHCommand(t, "web-1.lab", "uptime")
	require.NoError(t, err, stderr)
	assert.Equal(t, "root ran uptime\n", stdout)
	assert.Contains(t, stderr, "Added web-1.lab's host key")

	code, _, err := runPandaSSH(t, "web-1.lab", "exit 3")
	require.NoError(t, err)
	assert.Equal(t, 3, code, "the remote exit status comes back")

	code, stdout, err = runPandaSSH(t, "admin@web-2.lab", "id")
	require.NoError(t, err)
	assert.Zero(t, code)
	assert.Equal(t, "admin ran id\n", stdout)
	assert.Equal(t, []string{"root: uptime", "root: exit 3", "admin: id"}, network.Commands())

	signed := ca.Signed()
	require.Len(t, signed, 2, "the certificate for root@web-1.lab is reused")
	assert.Equal(t, []string{"admin@web-2.lab"}, signed[1].Principals)
	assert.Equal(t, "5m0s", signed[0].ValidBefore, "a subject token command gets at most five minutes, whatever ssh.lifetime says")

	known, err := os.ReadFile(sshKnownHostsPath())
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(string(known), "\n"), "each host's key is recorded the first time")
	assert.Contains(t, string(known), "web-1.lab "+string(ssh.MarshalAuthorizedKey(network.HostKey.PublicKey())),
		"the first connection records the host's ed25519 key, as OpenSSH would, not its certificate or ECDSA key")

	_, _, err = runPandaSSH(t, "web-3.lab", "uptime")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refused to forward to web-3.lab:22")
}

func TestSSHGivesPeopleHourLongCertificates(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "")
	t.Setenv("PATH", t.TempDir())

	people := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	network := sshtest.NewNetwork(t, ca.Key, "web-1.lab")
	writePandaConfig(t, servedAccessServer(t, []access.Entry{network.Entry(people.URL, ca.URL)}).URL, "")

	code, stdout, err := runPandaSSH(t, "web-1.lab", "hostname")
	require.NoError(t, err)
	assert.Zero(t, code)
	assert.Equal(t, "root ran hostname\n", stdout)
	assert.Equal(t, 1, people.deviceLogins())
	assert.Equal(t, "1h0m0s", ca.Signed()[0].ValidBefore)

	sshLifetime = "10m"
	target, err := resolveSSHTarget(context.Background(), io.Discard, "web-1.lab")
	require.NoError(t, err)
	assert.Equal(t, "10m", target.lifetime, "--lifetime wins")
}

func TestSSHRefusesAJumpHostWithAnotherKey(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	agents := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	network := sshtest.NewNetwork(t, ca.Key, "web-1.lab")

	entry := network.Entry(agents.URL, ca.URL)
	entry.SSH.JumpHostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshtest.NewSigner(t).PublicKey())))
	serveAgentSSHEntry(t, entry)

	_, _, err := runPandaSSH(t, "web-1.lab", "uptime")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "but ssh.jump_host_key is")
	assert.Empty(t, network.Commands())
}

func TestSSHRefusesAChangedHostKey(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	agents := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	network := sshtest.NewNetwork(t, ca.Key, "web-1.lab")
	serveAgentSSHEntry(t, network.Entry(agents.URL, ca.URL))

	other := sshtest.NewSigner(t).PublicKey()
	require.NoError(t, os.MkdirAll(filepath.Dir(sshKnownHostsPath()), 0o700))
	require.NoError(t, os.WriteFile(sshKnownHostsPath(), []byte("web-1.lab "+string(ssh.MarshalAuthorizedKey(other))), 0o600))

	_, _, err := runPandaSSH(t, "web-1.lab", "uptime")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ssh-keygen -R 'web-1.lab'")
	assert.Empty(t, network.Commands())
}

func TestSSHChecksHostsAgainstTheSystemKnownHosts(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	agents := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	network := sshtest.NewNetwork(t, ca.Key, "web-1.lab")
	serveAgentSSHEntry(t, network.Entry(agents.URL, ca.URL))

	system := filepath.Join(t.TempDir(), "ssh_known_hosts")
	sshaccess.SystemKnownHosts = []string{filepath.Join(t.TempDir(), "missing"), system}

	authorized := func(key ssh.PublicKey) string { return string(ssh.MarshalAuthorizedKey(key)) }

	for _, tc := range []struct {
		name, system string
		refused      bool
	}{
		{name: "a managed key that differs", system: "web-1.lab " + authorized(sshtest.NewSigner(t).PublicKey()), refused: true},
		{name: "a host CA that didn't sign the host's certificate", system: "@cert-authority *.lab " + authorized(sshtest.NewSigner(t).PublicKey()), refused: true},
		{name: "the managed key", system: "# managed\nweb-1.lab " + authorized(network.HostKey.PublicKey())},
		{name: "the host CA", system: "@cert-authority *.lab " + authorized(network.HostCA.PublicKey())},
	} {
		require.NoError(t, os.WriteFile(system, []byte(tc.system), 0o600), tc.name)
		require.NoError(t, os.RemoveAll(sshKnownHostsPath()), tc.name)

		_, stderr, err := runSSHCommand(t, "web-1.lab", "uptime")
		if tc.refused {
			require.Error(t, err, tc.name)

			continue
		}

		require.NoError(t, err, "%s: %s", tc.name, stderr)

		known, err := os.ReadFile(sshKnownHostsPath())
		require.NoError(t, err)
		assert.Empty(t, string(known), tc.name)
	}

	assert.Equal(t, []string{"root: uptime", "root: uptime"}, network.Commands(), "only the hosts the system file vouches for run the command")
}

func serveAgentSSHEntry(t *testing.T, entry access.Entry) {
	t.Helper()

	writePandaConfig(t, servedAccessServer(t, []access.Entry{entry}).URL, `access:
  - issuer_url: `+entry.IssuerURL+`
    client_id: `+entry.ClientID+`
    subject_token_client_id: `+entry.SubjectTokenClientID+`
`)
}

func TestSSHStopsWaitingForAHandshakeWhenCancelled(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	agents := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	network := sshtest.NewNetwork(t, ca.Key, "web-1.lab")

	network.AddHost("stall.lab", silentListener(t))

	stalledJump := network.Entry(agents.URL, ca.URL)
	stalledJump.SSH.Jump = "jump@" + silentListener(t)

	for name, tc := range map[string]struct {
		entry access.Entry
		host  string
	}{
		"jump host":                 {entry: stalledJump, host: "web-1.lab"},
		"host behind the jump host": {entry: network.Entry(agents.URL, ca.URL), host: "stall.lab"},
	} {
		t.Run(name, func(t *testing.T) {
			isolateKubeState(t)
			serveAgentSSHEntry(t, tc.entry)

			sshLogin, sshLifetime = "", ""
			target, err := resolveSSHTarget(context.Background(), io.Discard, tc.host)
			require.NoError(t, err)

			files, err := target.ensureCertificate(context.Background())
			require.NoError(t, err)

			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()

			start := time.Now()
			_, err = target.run(ctx, files, "uptime", false, strings.NewReader(""), io.Discard, io.Discard)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Less(t, time.Since(start), 5*time.Second)
		})
	}
}

func silentListener(t *testing.T) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			t.Cleanup(func() { _ = conn.Close() })
		}
	}()

	return listener.Addr().String()
}

func TestSSHRefusesALifetimeThatIsNotPositive(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	agents := newFakeKubeIssuer(t, 300)
	ca := sshtest.NewCA(t)
	network := sshtest.NewNetwork(t, ca.Key, "web-1.lab")

	entry := network.Entry(agents.URL, ca.URL)
	entry.SSH.Lifetime = "0s"
	serveAgentSSHEntry(t, entry)

	_, _, err := runPandaSSH(t, "web-1.lab", "uptime")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `ssh.lifetime "0s" is not a positive duration`)
	assert.Empty(t, ca.Signed(), "the CA's default lifetime never stands in for the five-minute cap")
}
