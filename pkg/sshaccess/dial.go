package sshaccess

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os/user"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ethpandaops/panda/pkg/access"
)

const connectTimeout = 30 * time.Second

// Target is one account on one host, with the CA and jump host that lead to it.
type Target struct {
	User string
	Host string
	SSH  access.SSH
}

// Principal is the only principal a certificate for the target names.
func (t Target) Principal() string {
	return t.User + "@" + t.Host
}

// Dial logs in to the target through its jump host with signer's certificate.
// Closing the client closes the whole path.
func (t Target) Dial(ctx context.Context, signer ssh.Signer, known KnownHosts) (*ssh.Client, error) {
	address := net.JoinHostPort(t.Host, "22")

	hostKey, algorithms, err := known.callback(address)
	if err != nil {
		return nil, err
	}

	connecting, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	firstHop := address
	if t.SSH.Jump != "" {
		_, jumpHost, jumpPort := ParseJump(t.SSH.Jump)
		firstHop = net.JoinHostPort(jumpHost, jumpPort)
	}

	first, err := new(net.Dialer).DialContext(connecting, "tcp", firstHop)
	if err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", firstHop, err)
	}

	connected := context.AfterFunc(connecting, func() { _ = first.Close() })

	client, err := t.login(connecting, first, signer, address, &ssh.ClientConfig{
		User:              t.User,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback:   hostKey,
		HostKeyAlgorithms: algorithms,
	})

	if !connected() {
		_ = first.Close()

		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		return nil, fmt.Errorf("connecting to %s: no SSH session within %s", t.Principal(), connectTimeout)
	}

	if err != nil {
		_ = first.Close()

		return nil, err
	}

	return client, nil
}

func (t Target) login(ctx context.Context, first net.Conn, signer ssh.Signer, address string, config *ssh.ClientConfig) (*ssh.Client, error) {
	conn, err := t.tunnel(ctx, first, signer, address)
	if err != nil {
		return nil, err
	}

	c, chans, reqs, err := ssh.NewClientConn(pathConn{Conn: conn, first: first}, address, config)
	if err != nil {
		return nil, fmt.Errorf("logging in to %s: %w", t.Principal(), err)
	}

	return ssh.NewClient(c, chans, reqs), nil
}

type pathConn struct {
	net.Conn
	first net.Conn
}

func (c pathConn) Close() error {
	err := c.Conn.Close()
	_ = c.first.Close()

	return err
}

func (t Target) tunnel(ctx context.Context, first net.Conn, signer ssh.Signer, address string) (net.Conn, error) {
	if t.SSH.Jump == "" {
		return first, nil
	}

	jumpUser, jumpHost, jumpPort := ParseJump(t.SSH.Jump)
	if jumpUser == "" {
		jumpUser = t.User
		if current, err := user.Current(); err == nil {
			jumpUser = current.Username
		}
	}

	jumpAddress := net.JoinHostPort(jumpHost, jumpPort)

	pinned, _, _, _, err := ssh.ParseAuthorizedKey([]byte(t.SSH.JumpHostKey))
	if err != nil {
		return nil, fmt.Errorf("ssh.jump_host_key %q: %w", t.SSH.JumpHostKey, err)
	}

	c, chans, reqs, err := ssh.NewClientConn(first, jumpAddress, &ssh.ClientConfig{
		User:              jumpUser,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback:   pinnedHostKey(pinned),
		HostKeyAlgorithms: hostKeyAlgorithms([]ssh.PublicKey{pinned}, false),
	})
	if err != nil {
		return nil, fmt.Errorf("logging in to jump host %s as %s: %w", jumpAddress, jumpUser, err)
	}

	conn, err := ssh.NewClient(c, chans, reqs).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("jump host %s refused to forward to %s: %w", jumpAddress, address, err)
	}

	return conn, nil
}

func pinnedHostKey(want ssh.PublicKey) ssh.HostKeyCallback {
	return func(hostname string, _ net.Addr, got ssh.PublicKey) error {
		if bytes.Equal(got.Marshal(), want.Marshal()) {
			return nil
		}

		return fmt.Errorf("jump host %s presented host key %s, but ssh.jump_host_key is %s",
			hostname, ssh.FingerprintSHA256(got), ssh.FingerprintSHA256(want))
	}
}

// ParseJump splits a [USER@]HOST[:PORT] jump host.
func ParseJump(jump string) (user, host, port string) {
	user, hostPort, hasUser := strings.Cut(jump, "@")
	if !hasUser {
		user, hostPort = "", jump
	}

	host, port, err := net.SplitHostPort(hostPort)
	if err != nil {
		return user, hostPort, "22"
	}

	return user, host, port
}
