package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	"golang.org/x/term"
)

const sshConnectTimeout = 30 * time.Second

func (t *sshTarget) run(ctx context.Context, files sshFiles, command string, tty bool, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	signer, err := loadCertSigner(files)
	if err != nil {
		return 0, err
	}

	known := knownHostsFile{path: files.knownHosts, notify: stderr}
	address := net.JoinHostPort(t.host, "22")

	hostKey, algorithms, err := known.callback(address)
	if err != nil {
		return 0, err
	}

	connecting, cancel := context.WithTimeout(ctx, sshConnectTimeout)
	defer cancel()

	firstHop := address
	if t.ssh.Jump != "" {
		_, jumpHost, jumpPort := parseJump(t.ssh.Jump)
		firstHop = net.JoinHostPort(jumpHost, jumpPort)
	}

	first, err := new(net.Dialer).DialContext(connecting, "tcp", firstHop)
	if err != nil {
		return 0, fmt.Errorf("connecting to %s: %w", firstHop, err)
	}
	defer func() { _ = first.Close() }()

	connected := context.AfterFunc(connecting, func() { _ = first.Close() })

	var (
		c     ssh.Conn
		chans <-chan ssh.NewChannel
		reqs  <-chan *ssh.Request
	)

	conn, err := t.tunnel(connecting, first, signer, address)
	if err == nil {
		c, chans, reqs, err = ssh.NewClientConn(conn, address, &ssh.ClientConfig{
			User:              t.user,
			Auth:              []ssh.AuthMethod{ssh.PublicKeys(signer)},
			HostKeyCallback:   hostKey,
			HostKeyAlgorithms: algorithms,
		})
		if err != nil {
			err = fmt.Errorf("logging in to %s: %w", t.principal(), err)
		}
	}

	if !connected() {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}

		return 0, fmt.Errorf("connecting to %s: no SSH session within %s", t.principal(), sshConnectTimeout)
	}

	if err != nil {
		return 0, err
	}

	client := ssh.NewClient(c, chans, reqs)
	defer func() { _ = client.Close() }()

	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()

	session, err := client.NewSession()
	if err != nil {
		return 0, fmt.Errorf("opening a session on %s: %w", t.host, err)
	}
	defer func() { _ = session.Close() }()

	session.Stdin, session.Stdout, session.Stderr = stdin, stdout, stderr

	if tty {
		restore, err := remoteTerminal(session, stdin)
		if err != nil {
			return 0, err
		}
		defer restore()
	}

	if command == "" {
		err = session.Shell()
		if err == nil {
			err = session.Wait()
		}
	} else {
		err = session.Run(command)
	}

	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		return exit.ExitStatus(), nil
	}

	if err != nil && ctx.Err() != nil {
		return 0, ctx.Err()
	}

	return 0, err
}

// tunnel presents the target's certificate to the jump host too, because the
// jump host only forwards to the host a certificate names.
func (t *sshTarget) tunnel(ctx context.Context, first net.Conn, signer ssh.Signer, address string) (net.Conn, error) {
	if t.ssh.Jump == "" {
		return first, nil
	}

	jumpUser, jumpHost, jumpPort := parseJump(t.ssh.Jump)
	if jumpUser == "" {
		jumpUser = t.user
		if current, err := user.Current(); err == nil {
			jumpUser = current.Username
		}
	}

	jumpAddress := net.JoinHostPort(jumpHost, jumpPort)

	pinned, _, _, _, err := ssh.ParseAuthorizedKey([]byte(t.ssh.JumpHostKey))
	if err != nil {
		return nil, fmt.Errorf("ssh.jump_host_key %q: %w", t.ssh.JumpHostKey, err)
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

func loadCertSigner(files sshFiles) (ssh.Signer, error) {
	keyData, err := os.ReadFile(files.key)
	if err != nil {
		return nil, fmt.Errorf("reading SSH key: %w", err)
	}

	key, err := ssh.ParsePrivateKey(keyData)
	if err != nil {
		return nil, fmt.Errorf("reading SSH key %s: %w", files.key, err)
	}

	certData, err := os.ReadFile(files.cert)
	if err != nil {
		return nil, fmt.Errorf("reading SSH certificate: %w", err)
	}

	parsed, _, _, _, err := ssh.ParseAuthorizedKey(certData)
	if err != nil {
		return nil, fmt.Errorf("reading SSH certificate %s: %w", files.cert, err)
	}

	cert, ok := parsed.(*ssh.Certificate)
	if !ok {
		return nil, fmt.Errorf("%s holds no certificate", files.cert)
	}

	return ssh.NewCertSigner(cert, key)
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

func remoteTerminal(session *ssh.Session, stdin io.Reader) (func(), error) {
	file, ok := stdin.(*os.File)
	if !ok || !term.IsTerminal(int(file.Fd())) {
		return nil, errors.New("-t needs a terminal on stdin")
	}

	fd := int(file.Fd())

	width, height, err := term.GetSize(fd)
	if err != nil {
		width, height = 80, 24
	}

	termType := os.Getenv("TERM")
	if termType == "" {
		termType = "xterm-256color"
	}

	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400}
	if err := session.RequestPty(termType, height, width, modes); err != nil {
		return nil, fmt.Errorf("requesting a terminal: %w", err)
	}

	state, err := term.MakeRaw(fd)
	if err != nil {
		return nil, fmt.Errorf("setting up the terminal: %w", err)
	}

	stopResizing := forwardTerminalResizes(fd, session)

	return func() {
		stopResizing()
		_ = term.Restore(fd, state)
	}, nil
}

var globalKnownHostsFiles = []string{"/etc/ssh/ssh_known_hosts", "/etc/ssh/ssh_known_hosts2"}

type knownHostsFile struct {
	path   string
	notify io.Writer
}

func (k knownHostsFile) callback(address string) (ssh.HostKeyCallback, []string, error) {
	if err := os.MkdirAll(filepath.Dir(k.path), 0o700); err != nil {
		return nil, nil, err
	}

	f, err := os.OpenFile(k.path, os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("opening known hosts: %w", err)
	}

	_ = f.Close()

	files := []string{k.path}

	for _, global := range globalKnownHostsFiles {
		if f, err := os.Open(global); err == nil {
			_ = f.Close()
			files = append(files, global)
		}
	}

	check, err := knownhosts.New(files...)
	if err != nil {
		return nil, nil, fmt.Errorf("reading known hosts: %w", err)
	}

	authorities := authorityLines(files)

	var (
		keys      []ssh.PublicKey
		certified bool
	)

	for _, known := range knownKeys(check, address) {
		if authorities[fileLine(known)] {
			certified = true
		} else {
			keys = append(keys, known.Key)
		}
	}

	return k.acceptNew(check, authorities), hostKeyAlgorithms(keys, certified), nil
}

func (k knownHostsFile) acceptNew(check ssh.HostKeyCallback, authorities map[string]bool) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := check(hostname, remote, key)
		host := knownhosts.Normalize(hostname)

		var keyErr *knownhosts.KeyError
		if !errors.As(err, &keyErr) {
			if _, ok := key.(*ssh.Certificate); ok && err != nil {
				return fmt.Errorf("%s presented a host certificate that its @cert-authority lines don't accept: %w", host, err)
			}

			return err
		}

		want := slices.DeleteFunc(keyErr.Want, func(known knownhosts.KnownKey) bool { return authorities[fileLine(known)] })
		if len(want) > 0 {
			return fmt.Errorf("%s presented host key %s, which doesn't match the one in %s. If the host was rebuilt, remove it with: ssh-keygen -R '%s' -f '%s'",
				host, ssh.FingerprintSHA256(key), want[0].Filename, host, want[0].Filename)
		}

		f, err := os.OpenFile(k.path, os.O_APPEND|os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return fmt.Errorf("saving host key: %w", err)
		}

		line := knownhosts.Line([]string{host}, key) + "\n"
		if info, statErr := f.Stat(); statErr == nil && info.Size() > 0 {
			last := make([]byte, 1)
			if _, err := f.ReadAt(last, info.Size()-1); err == nil && last[0] != '\n' {
				line = "\n" + line
			}
		}

		_, err = f.WriteString(line)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}

		if err != nil {
			return fmt.Errorf("saving host key: %w", err)
		}

		_, _ = fmt.Fprintf(k.notify, "Added %s's host key %s to %s.\n", host, ssh.FingerprintSHA256(key), k.path)

		return nil
	}
}

// knownKeys checks a key no host has, because knownhosts has no lookup and
// lists the expected keys only in its mismatch error. The list includes the
// @cert-authority lines that match the host.
func knownKeys(check ssh.HostKeyCallback, address string) []knownhosts.KnownKey {
	probe, err := ssh.NewPublicKey(ed25519.PublicKey(make([]byte, ed25519.PublicKeySize)))
	if err != nil {
		return nil
	}

	var keyErr *knownhosts.KeyError
	if !errors.As(check(address, &net.TCPAddr{IP: net.IPv4zero}, probe), &keyErr) {
		return nil
	}

	return keyErr.Want
}

// authorityLines finds the @cert-authority lines, which knownhosts reports
// among a host's keys without marking them.
func authorityLines(files []string) map[string]bool {
	authorities := make(map[string]bool)

	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}

		for i, line := range strings.Split(string(data), "\n") {
			if fields := strings.Fields(line); len(fields) > 0 && fields[0] == "@cert-authority" {
				authorities[fileLine(knownhosts.KnownKey{Filename: file, Line: i + 1})] = true
			}
		}
	}

	return authorities
}

func fileLine(known knownhosts.KnownKey) string {
	return fmt.Sprintf("%s:%d", known.Filename, known.Line)
}

// hostKeyAlgorithms makes a server with several host keys send one that can
// be checked, since it sends the client's first choice. It asks for a host
// certificate first only when a @cert-authority line covers the host. With no
// key known otherwise it asks for a plain key in OpenSSH's order, because
// x/crypto prefers host certificates, which panda can't check without a CA,
// and ranks ed25519 last.
func hostKeyAlgorithms(keys []ssh.PublicKey, certified bool) []string {
	var algorithms []string

	if certified {
		algorithms = append(algorithms,
			ssh.CertAlgoED25519v01,
			ssh.CertAlgoECDSA256v01, ssh.CertAlgoECDSA384v01, ssh.CertAlgoECDSA521v01,
			ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSASHA256v01,
		)
	}

	if len(keys) == 0 {
		return append(algorithms,
			ssh.KeyAlgoED25519,
			ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
			ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
		)
	}

	for _, key := range keys {
		if key.Type() == ssh.KeyAlgoRSA {
			algorithms = append(algorithms, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
		} else {
			algorithms = append(algorithms, key.Type())
		}
	}

	return algorithms
}
