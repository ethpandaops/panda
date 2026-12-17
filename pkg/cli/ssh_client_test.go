package cli

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/ethpandaops/panda/pkg/access"
)

// fakeSSHNetwork is a jump host in front of hosts. Like the real one, the
// jump host logs in only user "jump" with a CA certificate and forwards only
// to the host the certificate names; hosts log in USER when the certificate
// names USER@HOST. Hosts also hold an ECDSA key and a certificate from a host
// CA panda doesn't know, as real hosts may.
type fakeSSHNetwork struct {
	ca      ssh.PublicKey
	jumpKey ssh.Signer
	hostKey ssh.Signer
	hostCA  ssh.Signer
	jump    string

	mu    sync.Mutex
	hosts map[string]string
	runs  []string
}

func newFakeSSHNetwork(t *testing.T, ca ssh.PublicKey, hostnames ...string) *fakeSSHNetwork {
	t.Helper()

	n := &fakeSSHNetwork{ca: ca, jumpKey: newSSHSigner(t), hostKey: newSSHSigner(t), hostCA: newSSHSigner(t), hosts: make(map[string]string)}

	ecdsaKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	ecdsaSigner, err := ssh.NewSignerFromKey(ecdsaKey)
	require.NoError(t, err)

	hostCert := &ssh.Certificate{Key: n.hostKey.PublicKey(), CertType: ssh.HostCert, ValidPrincipals: hostnames, ValidBefore: ssh.CertTimeInfinity}
	require.NoError(t, hostCert.SignCert(rand.Reader, n.hostCA))

	certSigner, err := ssh.NewCertSigner(hostCert, n.hostKey)
	require.NoError(t, err)

	for _, hostname := range hostnames {
		cfg := &ssh.ServerConfig{PublicKeyCallback: n.certAuth(func(conn ssh.ConnMetadata) string { return conn.User() + "@" + hostname })}
		cfg.AddHostKey(certSigner)
		cfg.AddHostKey(ecdsaSigner)
		cfg.AddHostKey(n.hostKey)
		n.hosts[hostname] = serveFakeSSH(t, cfg, n.runSessions)
	}

	jumpCfg := &ssh.ServerConfig{PublicKeyCallback: n.certAuth(func(conn ssh.ConnMetadata) string {
		if conn.User() != "jump" {
			return ""
		}

		return "*"
	})}
	jumpCfg.AddHostKey(n.jumpKey)
	n.jump = serveFakeSSH(t, jumpCfg, n.forward)

	return n
}

func newSSHSigner(t *testing.T) ssh.Signer {
	t.Helper()

	_, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	signer, err := ssh.NewSignerFromKey(private)
	require.NoError(t, err)

	return signer
}

func (n *fakeSSHNetwork) entry(issuerURL, caURL string) access.Entry {
	return access.Entry{
		IssuerURL:            issuerURL,
		ClientID:             "people",
		SubjectTokenClientID: "agents",
		SSH: &access.SSH{
			CAURL:       caURL,
			Audience:    "ssh-ca",
			Jump:        "jump@" + n.jump,
			JumpHostKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(n.jumpKey.PublicKey()))),
			Domains:     []string{"lab"},
			User:        "root",
		},
	}
}

func (n *fakeSSHNetwork) certAuth(principal func(ssh.ConnMetadata) string) func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
	return func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		cert, ok := key.(*ssh.Certificate)
		if !ok || cert.CertType != ssh.UserCert || !bytes.Equal(cert.SignatureKey.Marshal(), n.ca.Marshal()) {
			return nil, fmt.Errorf("not a certificate from the CA")
		}

		want := principal(conn)
		if want == "*" && len(cert.ValidPrincipals) > 0 {
			want = cert.ValidPrincipals[0]
		}

		if err := new(ssh.CertChecker).CheckCert(want, cert); err != nil {
			return nil, err
		}

		return &ssh.Permissions{Extensions: map[string]string{"principals": strings.Join(cert.ValidPrincipals, ",")}}, nil
	}
}

func serveFakeSSH(t *testing.T, cfg *ssh.ServerConfig, handle func(*ssh.ServerConn, <-chan ssh.NewChannel)) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			nc, err := listener.Accept()
			if err != nil {
				return
			}

			go func() {
				conn, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					_ = nc.Close()

					return
				}

				go ssh.DiscardRequests(reqs)
				handle(conn, chans)
			}()
		}
	}()

	return listener.Addr().String()
}

func (n *fakeSSHNetwork) forward(conn *ssh.ServerConn, chans <-chan ssh.NewChannel) {
	for newChannel := range chans {
		if newChannel.ChannelType() != "direct-tcpip" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "only direct-tcpip")

			continue
		}

		var dest struct {
			Host     string
			Port     uint32
			OrigHost string
			OrigPort uint32
		}

		if err := ssh.Unmarshal(newChannel.ExtraData(), &dest); err != nil {
			_ = newChannel.Reject(ssh.ConnectionFailed, err.Error())

			continue
		}

		named := false
		for _, principal := range strings.Split(conn.Permissions.Extensions["principals"], ",") {
			named = named || strings.HasSuffix(principal, "@"+dest.Host)
		}

		n.mu.Lock()
		address, known := n.hosts[dest.Host]
		n.mu.Unlock()

		if !named || !known || dest.Port != 22 {
			_ = newChannel.Reject(ssh.Prohibited, "the certificate names another host")

			continue
		}

		upstream, err := net.Dial("tcp", address)
		if err != nil {
			_ = newChannel.Reject(ssh.ConnectionFailed, err.Error())

			continue
		}

		channel, requests, err := newChannel.Accept()
		if err != nil {
			_ = upstream.Close()

			continue
		}

		go ssh.DiscardRequests(requests)
		go func() {
			_, _ = io.Copy(channel, upstream)
			_ = channel.Close()
		}()
		go func() {
			_, _ = io.Copy(upstream, channel)
			_ = upstream.Close()
		}()
	}
}

func (n *fakeSSHNetwork) runSessions(conn *ssh.ServerConn, chans <-chan ssh.NewChannel) {
	for newChannel := range chans {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "only sessions")

			continue
		}

		channel, requests, err := newChannel.Accept()
		if err != nil {
			continue
		}

		go func() {
			defer func() { _ = channel.Close() }()

			for req := range requests {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)

					continue
				}

				var payload struct{ Command string }
				_ = ssh.Unmarshal(req.Payload, &payload)
				_ = req.Reply(true, nil)

				n.mu.Lock()
				n.runs = append(n.runs, conn.User()+": "+payload.Command)
				n.mu.Unlock()

				status := 0
				if code, ok := strings.CutPrefix(payload.Command, "exit "); ok {
					status, _ = strconv.Atoi(code)
				} else {
					_, _ = fmt.Fprintf(channel, "%s ran %s\n", conn.User(), payload.Command)
				}

				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(status)}))

				return
			}
		}()
	}
}

func (n *fakeSSHNetwork) commands() []string {
	n.mu.Lock()
	defer n.mu.Unlock()

	return slices.Clone(n.runs)
}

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
	ca := newFakeSSHCA(t)
	network := newFakeSSHNetwork(t, ca.key, "web-1.lab", "web-2.lab")

	entry := network.entry(agents.URL, ca.URL)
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
	assert.Equal(t, []string{"root: uptime", "root: exit 3", "admin: id"}, network.commands())

	signed := ca.signed()
	require.Len(t, signed, 2, "the certificate for root@web-1.lab is reused")
	assert.Equal(t, []string{"admin@web-2.lab"}, signed[1].Principals)
	assert.Equal(t, "5m0s", signed[0].ValidBefore, "a subject token command gets at most five minutes, whatever ssh.lifetime says")

	known, err := os.ReadFile(sshKnownHostsPath())
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(string(known), "\n"), "each host's key is recorded the first time")
	assert.Contains(t, string(known), "web-1.lab "+string(ssh.MarshalAuthorizedKey(network.hostKey.PublicKey())),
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
	ca := newFakeSSHCA(t)
	network := newFakeSSHNetwork(t, ca.key, "web-1.lab")
	writePandaConfig(t, servedAccessServer(t, []access.Entry{network.entry(people.URL, ca.URL)}).URL, "")

	code, stdout, err := runPandaSSH(t, "web-1.lab", "hostname")
	require.NoError(t, err)
	assert.Zero(t, code)
	assert.Equal(t, "root ran hostname\n", stdout)
	assert.Equal(t, 1, people.deviceLogins())
	assert.Equal(t, "1h0m0s", ca.signed()[0].ValidBefore)

	sshLifetime = "10m"
	target, err := resolveSSHTarget(context.Background(), io.Discard, "web-1.lab")
	require.NoError(t, err)
	assert.Equal(t, "10m", target.lifetime, "--lifetime wins")
}

func TestSSHRefusesAJumpHostWithAnotherKey(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	agents := newFakeKubeIssuer(t, 300)
	ca := newFakeSSHCA(t)
	network := newFakeSSHNetwork(t, ca.key, "web-1.lab")

	entry := network.entry(agents.URL, ca.URL)
	entry.SSH.JumpHostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(newSSHSigner(t).PublicKey())))
	serveAgentSSHEntry(t, entry)

	_, _, err := runPandaSSH(t, "web-1.lab", "uptime")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "but ssh.jump_host_key is")
	assert.Empty(t, network.commands())
}

func TestSSHRefusesAChangedHostKey(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	agents := newFakeKubeIssuer(t, 300)
	ca := newFakeSSHCA(t)
	network := newFakeSSHNetwork(t, ca.key, "web-1.lab")
	serveAgentSSHEntry(t, network.entry(agents.URL, ca.URL))

	other := newSSHSigner(t).PublicKey()
	require.NoError(t, os.MkdirAll(filepath.Dir(sshKnownHostsPath()), 0o700))
	require.NoError(t, os.WriteFile(sshKnownHostsPath(), []byte("web-1.lab "+string(ssh.MarshalAuthorizedKey(other))), 0o600))

	_, _, err := runPandaSSH(t, "web-1.lab", "uptime")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ssh-keygen -R 'web-1.lab'")
	assert.Empty(t, network.commands())
}

func TestSSHChecksHostsAgainstTheSystemKnownHosts(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	agents := newFakeKubeIssuer(t, 300)
	ca := newFakeSSHCA(t)
	network := newFakeSSHNetwork(t, ca.key, "web-1.lab")
	serveAgentSSHEntry(t, network.entry(agents.URL, ca.URL))

	system := filepath.Join(t.TempDir(), "ssh_known_hosts")
	globalKnownHostsFiles = []string{filepath.Join(t.TempDir(), "missing"), system}

	authorized := func(key ssh.PublicKey) string { return string(ssh.MarshalAuthorizedKey(key)) }

	for _, tc := range []struct {
		name, system, refusal string
	}{
		{name: "a managed key that differs", system: "web-1.lab " + authorized(newSSHSigner(t).PublicKey()), refusal: "doesn't match the one in " + system},
		{name: "a host CA that didn't sign the host's certificate", system: "@cert-authority *.lab " + authorized(newSSHSigner(t).PublicKey()), refusal: "no authorities for hostname"},
		{name: "the managed key", system: "# managed\nweb-1.lab " + authorized(network.hostKey.PublicKey())},
		{name: "the host CA", system: "@cert-authority *.lab " + authorized(network.hostCA.PublicKey())},
	} {
		require.NoError(t, os.WriteFile(system, []byte(tc.system), 0o600), tc.name)
		require.NoError(t, os.RemoveAll(sshKnownHostsPath()), tc.name)

		_, stderr, err := runSSHCommand(t, "web-1.lab", "uptime")
		if tc.refusal != "" {
			require.Error(t, err, tc.name)
			assert.Contains(t, err.Error(), tc.refusal, tc.name)

			continue
		}

		require.NoError(t, err, "%s: %s", tc.name, stderr)
		assert.NotContains(t, stderr, "Added web-1.lab's host key", "%s: a host the system file vouches for isn't trusted on first use", tc.name)

		known, err := os.ReadFile(sshKnownHostsPath())
		require.NoError(t, err)
		assert.Empty(t, string(known), tc.name)
	}

	assert.Equal(t, []string{"root: uptime", "root: uptime"}, network.commands(), "only the hosts the system file vouches for run the command")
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
	ca := newFakeSSHCA(t)
	network := newFakeSSHNetwork(t, ca.key, "web-1.lab")

	network.mu.Lock()
	network.hosts["stall.lab"] = silentListener(t)
	network.mu.Unlock()

	stalledJump := network.entry(agents.URL, ca.URL)
	stalledJump.SSH.Jump = "jump@" + silentListener(t)

	for name, tc := range map[string]struct {
		entry access.Entry
		host  string
	}{
		"jump host":                 {entry: stalledJump, host: "web-1.lab"},
		"host behind the jump host": {entry: network.entry(agents.URL, ca.URL), host: "stall.lab"},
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

func TestSSHKeepsTheLastKnownHostWhenTheFileLacksAFinalNewline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssh_known_hosts")
	old := newSSHSigner(t).PublicKey()
	require.NoError(t, os.WriteFile(path, []byte(strings.TrimSpace("old.lab "+string(ssh.MarshalAuthorizedKey(old)))), 0o600))

	known := knownHostsFile{path: path, notify: io.Discard}

	check, _, err := known.callback("new.lab:22")
	require.NoError(t, err)
	require.NoError(t, check("new.lab:22", &net.TCPAddr{}, newSSHSigner(t).PublicKey()))

	check, _, err = known.callback("old.lab:22")
	require.NoError(t, err)
	assert.ErrorContains(t, check("old.lab:22", &net.TCPAddr{}, newSSHSigner(t).PublicKey()), "doesn't match",
		"recording a new host must not unpin the one on the unterminated last line")
}

func TestSSHRefusesALifetimeThatIsNotPositive(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	agents := newFakeKubeIssuer(t, 300)
	ca := newFakeSSHCA(t)
	network := newFakeSSHNetwork(t, ca.key, "web-1.lab")

	entry := network.entry(agents.URL, ca.URL)
	entry.SSH.Lifetime = "0s"
	serveAgentSSHEntry(t, entry)

	_, _, err := runPandaSSH(t, "web-1.lab", "uptime")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `ssh.lifetime "0s" is not a positive duration`)
	assert.Empty(t, ca.signed(), "the CA's default lifetime never stands in for the five-minute cap")
}
