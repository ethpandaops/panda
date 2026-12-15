package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	"golang.org/x/term"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/configpath"
)

const sshDialTimeout = 15 * time.Second

var (
	sshLoginName string
	sshForceTTY  bool
)

var sshCmd = &cobra.Command{
	GroupID: groupSetup,
	Use:     "ssh [-l USER] [-t] [USER@]HOST.DOMAIN [COMMAND...]",
	Short:   "Open a shell or run a command on a host in the access list",
	Long: `Connect to HOST.DOMAIN, where DOMAIN is one of the SSH domains in the access
list, and run COMMAND there, or open a shell when there is none.

panda connects itself, so it needs no ssh installed. It gets a short-lived SSH
certificate for USER@HOST.DOMAIN from the domain's SSH CA, reaching the CA
with the same sign-in as 'panda kube token', and goes through the domain's jump
host. Certificates last an hour for people and five minutes with a subject
token command ($` + subjectTokenCommandEnv + `), and are reused while they last.

The user is USER, else -l, else the access list's ssh user, else your local
user name. The jump host's key must match the access list. A host's key is
saved to ssh_known_hosts in panda's config directory the first time, and must
match after that.

'panda ssh setup', which 'panda login' runs, lets plain ssh, scp and rsync
reach the same hosts. panda reads the access list the last 'panda login' or
setup command got from the proxy, together with the access section of your
config.`,
	Args: cobra.MinimumNArgs(1),
	RunE: runSSH,
}

var sshCertCmd = &cobra.Command{
	Use:   "cert [USER@]HOST.DOMAIN",
	Short: "Get an SSH certificate for a host and print its path",
	Long: `Make sure panda holds an SSH certificate for USER@HOST.DOMAIN that is valid
for at least another minute, getting a new one from the CA when it doesn't, and
print the certificate's path. ssh runs this before it connects to a host
'panda ssh setup' configured.`,
	Args: cobra.ExactArgs(1),
	RunE: runSSHCert,
}

var sshProxyCmd = &cobra.Command{
	Use:    "proxy USER@HOST.DOMAIN PORT",
	Short:  "Connect stdin and stdout to a host's port through its jump host, for ssh's ProxyCommand",
	Hidden: true,
	Args:   cobra.ExactArgs(2),
	RunE:   runSSHProxy,
}

func init() {
	rootCmd.AddCommand(sshCmd)
	sshCmd.AddCommand(sshCertCmd, sshProxyCmd)

	sshCmd.Flags().SetInterspersed(false)
	sshCmd.Flags().StringVarP(&sshLoginName, "login", "l", "", "user to log in as")
	sshCmd.Flags().BoolVarP(&sshForceTTY, "tty", "t", false, "allocate a terminal even when running a command")
}

type sshHost struct {
	name    string
	user    string
	cfg     *access.SSH
	session *session
}

func (h *sshHost) principal() string {
	return h.user + "@" + h.name
}

func runSSH(cmd *cobra.Command, args []string) error {
	ctx := commandContext(cmd)

	host, err := resolveSSHHost(args[0], sshLoginName, cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	tty := sshForceTTY || (len(args) == 1 && term.IsTerminal(int(os.Stdin.Fd())))

	code, err := sshRun(ctx, host, strings.Join(args[1:], " "), tty, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	if code != 0 {
		os.Exit(code)
	}

	return nil
}

func runSSHCert(cmd *cobra.Command, args []string) error {
	host, err := resolveSSHHost(args[0], "", cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	certs, err := openSSHCerts(host.cfg.CAURL)
	if err != nil {
		return err
	}

	if _, err := certs.signer(commandContext(cmd), host.session, host.cfg, host.principal()); err != nil {
		return err
	}

	_, _ = fmt.Fprintln(cmd.OutOrStdout(), certs.certPath(host.principal()))

	return nil
}

func (h *sshHost) signer(ctx context.Context) (ssh.Signer, error) {
	certs, err := openSSHCerts(h.cfg.CAURL)
	if err != nil {
		return nil, err
	}

	return certs.signer(ctx, h.session, h.cfg, h.principal())
}

func runSSHProxy(cmd *cobra.Command, args []string) error {
	ctx := commandContext(cmd)

	host, err := resolveSSHHost(args[0], "", cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	signer, err := host.signer(ctx)
	if err != nil {
		return err
	}

	conn, closeTunnel, err := sshTunnel(ctx, host, signer, args[1])
	if err != nil {
		return err
	}
	defer closeTunnel()

	go func() {
		_, _ = io.Copy(conn, cmd.InOrStdin())

		if half, ok := conn.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		}
	}()

	_, err = io.Copy(cmd.OutOrStdout(), conn)

	return err
}

func resolveSSHHost(destination, loginName string, prompt io.Writer) (*sshHost, error) {
	name, hostname, found := strings.Cut(destination, "@")
	if !found {
		name, hostname = loginName, destination
	}

	hostname = strings.TrimSuffix(strings.ToLower(hostname), ".")

	entries, err := sshAccessList()
	if err != nil {
		return nil, err
	}

	var (
		match   *access.Entry
		longest int
		domains []string
	)

	for i, entry := range entries {
		if entry.SSH == nil {
			continue
		}

		for _, domain := range entry.SSH.Domains {
			domains = append(domains, domain)

			if strings.HasSuffix(hostname, "."+strings.ToLower(domain)) && len(domain) > longest {
				match, longest = &entries[i], len(domain)
			}
		}
	}

	if match == nil {
		if len(domains) == 0 {
			return nil, errors.New("the access list has no SSH domains: run 'panda login', or add an ssh block to the access section of config.user.yaml")
		}

		return nil, fmt.Errorf("%s is in none of the SSH domains %s; name hosts HOST.DOMAIN, and run 'panda ssh setup' if the access list changed",
			hostname, strings.Join(domains, ", "))
	}

	if name == "" {
		name = match.SSH.User
	}

	if name == "" {
		current, err := user.Current()
		if err != nil {
			return nil, fmt.Errorf("finding your user name: %w; pass -l USER", err)
		}

		name = current.Username
	}

	return &sshHost{
		name:    hostname,
		user:    name,
		cfg:     match.SSH,
		session: entrySession(*match, os.Getenv(subjectTokenCommandEnv), prompt, true),
	}, nil
}

// sshAccessList asks no server because ssh runs panda for every connection.
func sshAccessList() ([]access.Entry, error) {
	local, err := localAccess()
	if err != nil {
		return nil, err
	}

	merged := access.Merge(loadSavedAccess(), local)
	if err := access.Validate(merged); err != nil {
		return nil, fmt.Errorf("access list: %w", err)
	}

	return merged, nil
}

func savedAccessPath() string {
	return filepath.Join(configpath.DefaultConfigDir(), "infrastructure.json")
}

func loadSavedAccess() []access.Entry {
	data, err := os.ReadFile(savedAccessPath())
	if err != nil {
		return nil
	}

	var entries []access.Entry
	if err := json.Unmarshal(data, &entries); err != nil {
		log.WithError(err).Warn("Ignoring the saved access list")

		return nil
	}

	return entries
}

func saveServedAccess(entries []access.Entry) error {
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}

	path := savedAccessPath()

	existing, err := os.ReadFile(path)
	if err == nil && bytes.Equal(existing, data) || errors.Is(err, fs.ErrNotExist) && len(entries) == 0 {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	return writeFileAtomic(path, data)
}

// sshTunnel presents the host's certificate to the jump host too, because the
// jump host only forwards to the host a certificate names.
func sshTunnel(ctx context.Context, host *sshHost, signer ssh.Signer, port string) (net.Conn, func(), error) {
	target := net.JoinHostPort(host.name, port)
	dialer := net.Dialer{Timeout: sshDialTimeout}

	if host.cfg.Jump == "" {
		conn, err := dialer.DialContext(ctx, "tcp", target)
		if err != nil {
			return nil, nil, fmt.Errorf("connecting to %s: %w", target, err)
		}

		return conn, func() { _ = conn.Close() }, nil
	}

	jumpUser, jumpAddress, err := host.cfg.JumpHost()
	if err != nil {
		return nil, nil, err
	}

	if jumpUser == "" {
		jumpUser = host.user
	}

	hostKey, algorithms, err := jumpHostKeyCallback(host.cfg.JumpHostKey)
	if err != nil {
		return nil, nil, err
	}

	jump, err := sshHandshake(ctx, &dialer, jumpAddress, &ssh.ClientConfig{
		User:              jumpUser,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback:   hostKey,
		HostKeyAlgorithms: algorithms,
		Timeout:           sshDialTimeout,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("signing in to jump host %s as %s: %w", jumpAddress, jumpUser, err)
	}

	conn, err := jump.DialContext(ctx, "tcp", target)
	if err != nil {
		_ = jump.Close()

		return nil, nil, fmt.Errorf("jump host %s refused to forward to %s: %w", jumpAddress, target, err)
	}

	return conn, func() { _ = conn.Close(); _ = jump.Close() }, nil
}

func sshHandshake(ctx context.Context, dialer *net.Dialer, address string, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}

	c, chans, reqs, err := ssh.NewClientConn(conn, address, cfg)
	if err != nil {
		_ = conn.Close()

		return nil, err
	}

	return ssh.NewClient(c, chans, reqs), nil
}

func sshRun(ctx context.Context, host *sshHost, command string, tty bool, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	address := net.JoinHostPort(host.name, "22")
	known := knownHostsFile{path: sshKnownHostsPath(), notify: stderr}

	hostKey, algorithms, err := known.callback(address)
	if err != nil {
		return 0, err
	}

	signer, err := host.signer(ctx)
	if err != nil {
		return 0, err
	}

	conn, closeTunnel, err := sshTunnel(ctx, host, signer, "22")
	if err != nil {
		return 0, err
	}
	defer closeTunnel()

	c, chans, reqs, err := ssh.NewClientConn(conn, address, &ssh.ClientConfig{
		User:              host.user,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback:   hostKey,
		HostKeyAlgorithms: algorithms,
		Timeout:           sshDialTimeout,
	})
	if err != nil {
		return 0, fmt.Errorf("signing in to %s: %w", host.principal(), err)
	}

	client := ssh.NewClient(c, chans, reqs)
	defer func() { _ = client.Close() }()

	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()

	session, err := client.NewSession()
	if err != nil {
		return 0, fmt.Errorf("opening a session on %s: %w", host.name, err)
	}
	defer func() { _ = session.Close() }()

	session.Stdin, session.Stdout, session.Stderr = stdin, stdout, stderr

	if tty {
		restore, err := sshTerminal(session, stdin)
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

func sshTerminal(session *ssh.Session, stdin io.Reader) (func(), error) {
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

func jumpHostKeyCallback(pinned string) (ssh.HostKeyCallback, []string, error) {
	if pinned == "" {
		known := knownHostsFile{path: sshKnownHostsPath(), notify: os.Stderr}

		return known.callbackForAnyAddress()
	}

	want, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pinned))
	if err != nil {
		return nil, nil, fmt.Errorf("jump_host_key: %w", err)
	}

	return func(hostname string, _ net.Addr, got ssh.PublicKey) error {
		if bytes.Equal(got.Marshal(), want.Marshal()) {
			return nil
		}

		return fmt.Errorf("jump host %s offered host key %s, but the access list pins %s",
			hostname, ssh.FingerprintSHA256(got), ssh.FingerprintSHA256(want))
	}, hostKeyAlgorithms([]ssh.PublicKey{want}), nil
}

func sshKnownHostsPath() string {
	return filepath.Join(configpath.DefaultConfigDir(), "ssh_known_hosts")
}

type knownHostsFile struct {
	path   string
	notify io.Writer
}

func (k knownHostsFile) callback(address string) (ssh.HostKeyCallback, []string, error) {
	check, err := k.load()
	if err != nil {
		return nil, nil, err
	}

	return k.acceptNew(check), hostKeyAlgorithms(knownKeys(check, address)), nil
}

func (k knownHostsFile) callbackForAnyAddress() (ssh.HostKeyCallback, []string, error) {
	check, err := k.load()
	if err != nil {
		return nil, nil, err
	}

	return k.acceptNew(check), nil, nil
}

func (k knownHostsFile) load() (ssh.HostKeyCallback, error) {
	if err := os.MkdirAll(filepath.Dir(k.path), 0o700); err != nil {
		return nil, err
	}

	f, err := os.OpenFile(k.path, os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening known hosts: %w", err)
	}

	_ = f.Close()

	check, err := knownhosts.New(k.path)
	if err != nil {
		return nil, fmt.Errorf("reading known hosts %s: %w", k.path, err)
	}

	return check, nil
}

func (k knownHostsFile) acceptNew(check ssh.HostKeyCallback) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := check(hostname, remote, key)

		var keyErr *knownhosts.KeyError
		if !errors.As(err, &keyErr) {
			return err
		}

		host := knownhosts.Normalize(hostname)

		if len(keyErr.Want) > 0 {
			return fmt.Errorf("%s offered host key %s, which doesn't match the one in %s. If the host was rebuilt, remove it with: ssh-keygen -R '%s' -f '%s'",
				host, ssh.FingerprintSHA256(key), k.path, host, k.path)
		}

		f, err := os.OpenFile(k.path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
		if err != nil {
			return fmt.Errorf("saving host key: %w", err)
		}

		_, err = fmt.Fprintln(f, knownhosts.Line([]string{host}, key))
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
// lists the expected keys only in its mismatch error.
func knownKeys(check ssh.HostKeyCallback, address string) []ssh.PublicKey {
	probe, err := ssh.NewPublicKey(ed25519.PublicKey(make([]byte, ed25519.PublicKeySize)))
	if err != nil {
		return nil
	}

	var keyErr *knownhosts.KeyError
	if !errors.As(check(address, &net.TCPAddr{IP: net.IPv4zero}, probe), &keyErr) {
		return nil
	}

	keys := make([]ssh.PublicKey, 0, len(keyErr.Want))
	for _, known := range keyErr.Want {
		keys = append(keys, known.Key)
	}

	return keys
}

// hostKeyAlgorithms makes a server with several host keys send one the
// known_hosts file can verify, since it sends the client's first choice.
func hostKeyAlgorithms(keys []ssh.PublicKey) []string {
	var algorithms []string

	for _, key := range keys {
		if key.Type() == ssh.KeyAlgoRSA {
			algorithms = append(algorithms, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA)
		} else {
			algorithms = append(algorithms, key.Type())
		}
	}

	return algorithms
}
