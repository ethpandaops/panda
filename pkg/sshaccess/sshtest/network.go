package sshtest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/ethpandaops/panda/pkg/access"
)

// Network is a jump host and the hosts behind it, which admit certificates
// signed by one CA.
type Network struct {
	ca      ssh.PublicKey
	jumpKey ssh.Signer
	HostKey ssh.Signer
	HostCA  ssh.Signer
	jump    string

	mu    sync.Mutex
	hosts map[string]string
	runs  []string
}

// NewNetwork starts a jump host and one host for each hostname.
func NewNetwork(t testing.TB, ca ssh.PublicKey, hostnames ...string) *Network {
	t.Helper()

	n := &Network{ca: ca, jumpKey: NewSigner(t), HostKey: NewSigner(t), HostCA: NewSigner(t), hosts: make(map[string]string)}

	ecdsaKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	ecdsaSigner, err := ssh.NewSignerFromKey(ecdsaKey)
	require.NoError(t, err)

	hostCert := &ssh.Certificate{Key: n.HostKey.PublicKey(), CertType: ssh.HostCert, ValidPrincipals: hostnames, ValidBefore: ssh.CertTimeInfinity}
	require.NoError(t, hostCert.SignCert(rand.Reader, n.HostCA))

	certSigner, err := ssh.NewCertSigner(hostCert, n.HostKey)
	require.NoError(t, err)

	for _, hostname := range hostnames {
		cfg := &ssh.ServerConfig{PublicKeyCallback: n.certAuth(func(conn ssh.ConnMetadata) string { return conn.User() + "@" + hostname })}
		cfg.AddHostKey(certSigner)
		cfg.AddHostKey(ecdsaSigner)
		cfg.AddHostKey(n.HostKey)
		n.hosts[hostname] = serve(t, cfg, n.runSessions)
	}

	jumpCfg := &ssh.ServerConfig{PublicKeyCallback: n.certAuth(func(conn ssh.ConnMetadata) string {
		if conn.User() != "jump" {
			return ""
		}

		return "*"
	})}
	jumpCfg.AddHostKey(n.jumpKey)
	n.jump = serve(t, jumpCfg, n.forward)

	return n
}

// NewSigner returns a new ed25519 key.
func NewSigner(t testing.TB) ssh.Signer {
	t.Helper()

	_, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	signer, err := ssh.NewSignerFromKey(private)
	require.NoError(t, err)

	return signer
}

// Entry is the access entry that leads to the network.
func (n *Network) Entry(issuerURL, caURL string) access.Entry {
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

func (n *Network) certAuth(principal func(ssh.ConnMetadata) string) func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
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

func serve(t testing.TB, cfg *ssh.ServerConfig, handle func(*ssh.ServerConn, <-chan ssh.NewChannel)) string {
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

func (n *Network) forward(conn *ssh.ServerConn, chans <-chan ssh.NewChannel) {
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

func (n *Network) runSessions(conn *ssh.ServerConn, chans <-chan ssh.NewChannel) {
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

// AddHost makes the jump host forward hostname to address.
func (n *Network) AddHost(hostname, address string) {
	n.mu.Lock()
	defer n.mu.Unlock()

	n.hosts[hostname] = address
}

// Commands lists what ran, as "account: command".
func (n *Network) Commands() []string {
	n.mu.Lock()
	defer n.mu.Unlock()

	return slices.Clone(n.runs)
}
