package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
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

type sshSignRequest struct {
	PublicKey   []byte   `json:"publicKey"`
	OTT         string   `json:"ott"`
	CertType    string   `json:"certType"`
	Principals  []string `json:"principals"`
	ValidBefore string   `json:"validBefore"`
}

// fakeSSHCA signs user certificates like step-ca's POST /1.0/ssh/sign, for
// one-time tokens the fake issuer exchanged.
type fakeSSHCA struct {
	*httptest.Server

	key ssh.Signer

	mu       sync.Mutex
	requests []sshSignRequest
}

func newFakeSSHCA(t *testing.T) *fakeSSHCA {
	t.Helper()

	ca := &fakeSSHCA{key: newSSHSigner(t)}
	ca.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/1.0/ssh/sign" {
			http.NotFound(w, r)

			return
		}

		var req sshSignRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)

			return
		}

		ca.mu.Lock()
		ca.requests = append(ca.requests, req)
		ca.mu.Unlock()

		if !strings.HasPrefix(req.OTT, "cluster-token-") {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"status":401,"message":"The request lacked necessary authorization to be completed."}`))

			return
		}

		key, err := ssh.ParsePublicKey(req.PublicKey)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)

			return
		}

		lifetime, err := time.ParseDuration(req.ValidBefore)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)

			return
		}

		now := time.Now()
		cert := &ssh.Certificate{
			Key:             key,
			CertType:        ssh.UserCert,
			KeyId:           req.Principals[0],
			ValidPrincipals: req.Principals,
			ValidAfter:      uint64(now.Add(-time.Minute).Unix()),
			ValidBefore:     uint64(now.Add(lifetime).Unix()),
		}

		if err := cert.SignCert(rand.Reader, ca.key); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)

			return
		}

		_ = json.NewEncoder(w).Encode(map[string]string{"crt": base64.StdEncoding.EncodeToString(cert.Marshal())})
	}))
	t.Cleanup(ca.Close)

	return ca
}

func (ca *fakeSSHCA) signed() []sshSignRequest {
	ca.mu.Lock()
	defer ca.mu.Unlock()

	return slices.Clone(ca.requests)
}

func newSSHSigner(t *testing.T) ssh.Signer {
	t.Helper()

	_, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	signer, err := ssh.NewSignerFromKey(private)
	require.NoError(t, err)

	return signer
}

// fakeSSHNetwork is a jump host in front of hosts with names in a domain.
// Like the real one, the jump host signs in only user "jump" with a CA
// certificate and forwards only to the host the certificate names; hosts
// sign in USER when the certificate names USER@HOST.
type fakeSSHNetwork struct {
	ca      ssh.PublicKey
	jumpKey ssh.Signer
	hostKey ssh.Signer
	jump    string

	mu    sync.Mutex
	hosts map[string]string
	runs  []string
}

func newFakeSSHNetwork(t *testing.T, ca ssh.PublicKey, hostnames ...string) *fakeSSHNetwork {
	t.Helper()

	n := &fakeSSHNetwork{ca: ca, jumpKey: newSSHSigner(t), hostKey: newSSHSigner(t), hosts: make(map[string]string)}

	for _, hostname := range hostnames {
		cfg := &ssh.ServerConfig{PublicKeyCallback: n.certAuth(func(conn ssh.ConnMetadata) string { return conn.User() + "@" + hostname })}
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

func (n *fakeSSHNetwork) entry(issuerURL, caURL string) access.Entry {
	return access.Entry{
		IssuerURL: issuerURL,
		ClientID:  "people",
		SSH: &access.SSH{
			CAURL:       caURL,
			Audience:    "ssh-ca",
			Jump:        "jump@" + n.jump,
			JumpHostKey: string(ssh.MarshalAuthorizedKey(n.jumpKey.PublicKey())),
			Domains:     []string{"eu"},
			User:        "root",
		},
	}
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

func runFakeSSH(t *testing.T, destination, command string) (int, string, error) {
	t.Helper()

	host, err := resolveSSHHost(destination, "", io.Discard)
	if err != nil {
		return 0, "", err
	}

	var stdout bytes.Buffer

	code, err := sshRun(context.Background(), host, command, false, strings.NewReader(""), &stdout, io.Discard)

	return code, stdout.String(), err
}

func TestSSHRunsCommandsThroughTheJumpHostWithOneCertificatePerHost(t *testing.T) {
	isolateKubeState(t)
	writePandaConfig(t, "http://127.0.0.1:1", "")
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	issuer := newFakeKubeIssuer(t, 3600)
	ca := newFakeSSHCA(t)
	network := newFakeSSHNetwork(t, ca.key.PublicKey(), "web1.eu", "web2.eu")

	entry := network.entry("https://people.example.com/", ca.URL)
	entry.SubjectTokenIssuerURL = issuer.URL
	entry.SubjectTokenClientID = "agents"
	entry.SSH.Lifetime = "1h"
	require.NoError(t, saveServedAccess([]access.Entry{entry}))

	code, stdout, err := runFakeSSH(t, "web1.eu", "uptime")
	require.NoError(t, err)
	assert.Zero(t, code)
	assert.Equal(t, "root ran uptime\n", stdout)

	code, _, err = runFakeSSH(t, "web1.eu", "exit 3")
	require.NoError(t, err)
	assert.Equal(t, 3, code, "the remote exit status is returned")

	code, stdout, err = runFakeSSH(t, "admin@web2.eu", "id")
	require.NoError(t, err)
	assert.Zero(t, code)
	assert.Equal(t, "admin ran id\n", stdout)

	signed := ca.signed()
	require.Len(t, signed, 2, "a certificate is reused while it lasts")
	assert.Equal(t, []string{"root@web1.eu"}, signed[0].Principals)
	assert.Equal(t, []string{"admin@web2.eu"}, signed[1].Principals)

	for _, req := range signed {
		assert.Equal(t, "user", req.CertType)
		assert.Equal(t, "5m0s", req.ValidBefore, "a subject token command gets five-minute certificates")
	}

	exchanges := issuer.exchanged()
	require.Len(t, exchanges, 2, "every certificate takes a fresh one-time token")
	assert.Equal(t, "ssh-ca", exchanges[0].Get("audience"))
	assert.Equal(t, "agents", exchanges[0].Get("client_id"))
	assert.Equal(t, "agent-jwt", exchanges[0].Get("subject_token"))
	assert.Equal(t, []string{"root: uptime", "root: exit 3", "admin: id"}, network.commands())

	known, err := os.ReadFile(sshKnownHostsPath())
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(string(known), "\n"), "each host's key is saved the first time")

	_, _, err = runFakeSSH(t, "web3.eu", "uptime")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the certificate names another host", "the jump host forwards only to hosts it knows")

	_, _, err = runFakeSSH(t, "web1.us", "uptime")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "none of the SSH domains eu")
}

func TestSSHRefusesHostKeysThatDontMatch(t *testing.T) {
	isolateKubeState(t)
	writePandaConfig(t, "http://127.0.0.1:1", "")
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	issuer := newFakeKubeIssuer(t, 3600)
	ca := newFakeSSHCA(t)
	network := newFakeSSHNetwork(t, ca.key.PublicKey(), "web1.eu")

	entry := network.entry(issuer.URL, ca.URL)
	pinned := entry.SSH.JumpHostKey
	entry.SSH.JumpHostKey = string(ssh.MarshalAuthorizedKey(newSSHSigner(t).PublicKey()))
	require.NoError(t, saveServedAccess([]access.Entry{entry}))

	_, _, err := runFakeSSH(t, "web1.eu", "uptime")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "but the access list pins")
	assert.Empty(t, network.commands())

	entry.SSH.JumpHostKey = pinned
	require.NoError(t, saveServedAccess([]access.Entry{entry}))

	other := newSSHSigner(t).PublicKey()
	require.NoError(t, os.MkdirAll(filepath.Dir(sshKnownHostsPath()), 0o700))
	require.NoError(t, os.WriteFile(sshKnownHostsPath(), []byte("web1.eu "+string(ssh.MarshalAuthorizedKey(other))), 0o600))

	_, _, err = runFakeSSH(t, "web1.eu", "uptime")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ssh-keygen -R 'web1.eu'")
	assert.Empty(t, network.commands())
}

func TestSSHSetupWritesTheConfigAndSignsInForCertificates(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv(subjectTokenCommandEnv, "")

	people := newFakeKubeIssuer(t, 3600)
	ca := newFakeSSHCA(t)
	network := newFakeSSHNetwork(t, ca.key.PublicKey(), "web1.eu")

	server := servedAccessServer(t, []access.Entry{network.entry(people.URL, ca.URL)})
	writePandaConfig(t, server.URL, "")

	home := os.Getenv("HOME")
	userConfig := filepath.Join(home, ".ssh", "config")
	original := "# my settings\nHost *\n  ServerAliveInterval 30\n"
	require.NoError(t, os.MkdirAll(filepath.Dir(userConfig), 0o700))
	require.NoError(t, os.WriteFile(userConfig, []byte(original), 0o644))

	stdout, stderr, err := runPandaCommand(t, "ssh", "setup", "--no-browser")
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "Set up ssh for hosts in eu")
	assert.Equal(t, 1, people.deviceLogins(), "setup signs in so ssh doesn't have to")

	data, err := os.ReadFile(userConfig)
	require.NoError(t, err)
	assert.Equal(t, "Include ~/.config/panda/ssh_config\n\n"+original, string(data), "only the Include line is added, first")

	info, err := os.Stat(userConfig)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), info.Mode().Perm())

	rendered, err := os.ReadFile(filepath.Join(home, ".config", "panda", "ssh_config"))
	require.NoError(t, err)

	dir, err := sshCertDir(ca.URL)
	require.NoError(t, err)

	assert.Contains(t, string(rendered), "\nHost *.eu\n  User root\n  IdentityFile "+dir+"/id_ed25519\n"+
		"  CertificateFile "+dir+"/%r@%h-cert.pub\n  IdentitiesOnly yes\n"+
		"  UserKnownHostsFile "+filepath.Join(home, ".config", "panda", "ssh_known_hosts")+"\n"+
		"  StrictHostKeyChecking accept-new\n  ProxyCommand panda ssh proxy %r@%h %p\n"+
		"\nMatch host *.eu exec \"panda ssh cert %r@%h\"\n")

	stdout, _, err = runPandaCommand(t, "ssh", "setup", "--no-browser")
	require.NoError(t, err)
	assert.Contains(t, stdout, "already set up")
	assert.Equal(t, 1, people.deviceLogins())

	data, err = os.ReadFile(userConfig)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(data), "Include"), "a second run adds nothing")

	stdout, _, err = runPandaCommand(t, "ssh", "cert", "web1.eu")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "root@web1.eu-cert.pub")+"\n", stdout)

	signed := ca.signed()
	require.Len(t, signed, 1)
	assert.Equal(t, "1h0m0s", signed[0].ValidBefore, "people get hour-long certificates")
	assert.Equal(t, "device-access-token", people.exchanged()[0].Get("subject_token"))

	code, out, err := runFakeSSH(t, "web1.eu", "hostname")
	require.NoError(t, err)
	assert.Zero(t, code)
	assert.Equal(t, "root ran hostname\n", out)
	assert.Len(t, ca.signed(), 1, "panda ssh uses the certificate ssh cert got")
}

func TestIncludeSSHConfigLeavesAnExistingIncludeAlone(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".config", "panda", "ssh_config")
	userConfig := filepath.Join(home, ".ssh", "config")
	require.NoError(t, os.MkdirAll(filepath.Dir(userConfig), 0o700))

	for name, content := range map[string]string{
		"top level, absolute and quoted": "Include \"" + path + "\"\nHost *\n  User me\n",
		"top level with =":               "include=~/.config/panda/ssh_config\n",
		"with other files":               "Include ~/.ssh/work ~/.config/panda/ssh_config\n",
	} {
		require.NoError(t, os.WriteFile(userConfig, []byte(content), 0o600))

		var warn bytes.Buffer

		changed, err := includeSSHConfig(userConfig, path, home, &warn)
		require.NoError(t, err, name)
		assert.False(t, changed, name)
		assert.Empty(t, warn.String(), name)
	}

	inBlock := "Host work\n  User me\n  Include ~/.config/panda/ssh_config\n"
	require.NoError(t, os.WriteFile(userConfig, []byte(inBlock), 0o600))

	var warn bytes.Buffer

	changed, err := includeSSHConfig(userConfig, path, home, &warn)
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Contains(t, warn.String(), "inside a Host or Match block on line 3")

	data, err := os.ReadFile(userConfig)
	require.NoError(t, err)
	assert.Equal(t, inBlock, string(data))
}

func TestIncludeSSHConfigWritesThroughASymlink(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".config", "panda", "ssh_config")
	userConfig := filepath.Join(home, ".ssh", "config")
	dotfile := filepath.Join(home, "dotfiles", "ssh_config")

	require.NoError(t, os.MkdirAll(filepath.Dir(userConfig), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Dir(dotfile), 0o700))
	require.NoError(t, os.WriteFile(dotfile, []byte("Host *\n"), 0o600))
	require.NoError(t, os.Symlink(dotfile, userConfig))

	changed, err := includeSSHConfig(userConfig, path, home, io.Discard)
	require.NoError(t, err)
	assert.True(t, changed)

	target, err := os.Readlink(userConfig)
	require.NoError(t, err)
	assert.Equal(t, dotfile, target, "the symlink stays")

	data, err := os.ReadFile(dotfile)
	require.NoError(t, err)
	assert.Equal(t, "Include ~/.config/panda/ssh_config\n\nHost *\n", string(data))
}
