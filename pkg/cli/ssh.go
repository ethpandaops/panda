package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	"golang.org/x/term"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/auth/store"
	"github.com/ethpandaops/panda/pkg/configpath"
)

const (
	sshCertMinValidity = 30 * time.Second
	sshSignTimeout     = 30 * time.Second
	sshPeopleLifetime  = time.Hour
	sshAgentLifetime   = 5 * time.Minute
)

var (
	sshLogin    string
	sshLifetime string
	sshTTY      bool
)

var sshCmd = &cobra.Command{
	GroupID: groupSetup,
	Use:     "ssh [flags] [USER@]HOST.DOMAIN [COMMAND...]",
	Short:   "Connect to a host with a short-lived SSH certificate",
	Hidden:  true,
	Long: `Connect to a host with a short-lived SSH certificate.

panda finds the access entry whose ssh.domains has the destination's domain,
gets a certificate for the principal USER@HOST.DOMAIN from the entry's SSH CA,
and connects through the entry's jump host with its own SSH client, so it needs
no ssh installed. The account is -l, else USER@, else the entry's ssh.user.
Flags stop at the destination, so the rest is the remote command. Without a
command, panda opens a shell in a remote terminal; -t asks for a terminal with
a command too. panda exits with the remote command's status.

panda exchanges a token for ssh.audience the way 'panda kube setup' does: the
output of $` + subjectTokenCommandEnv + ` or the entry's subject_token_command,
or your device login. Certificates last --lifetime, else the entry's
ssh.lifetime, else an hour; with a subject token command they last at most
five minutes unless --lifetime says otherwise. panda keeps the key and
certificate until 30 seconds before the certificate expires. The jump host must
present ssh.jump_host_key; hosts behind it are trusted on first use and
recorded in panda's own known_hosts.

Use 'panda ssh setup' to reach the same hosts with plain ssh, scp and rsync.`,
	Args: cobra.MinimumNArgs(1),
	RunE: runSSH,
}

var sshCertCmd = &cobra.Command{
	Use:   "cert [flags] [USER@]HOST.DOMAIN",
	Short: "Get an SSH certificate for a host and print its key path",
	Long: `Get an SSH certificate for the principal USER@HOST.DOMAIN, unless the cached
one is valid for at least 30 more seconds, and print the private key's path.
The certificate is next to it, with -cert.pub appended. The ssh config that
'panda ssh setup' writes runs this command before every connection.`,
	Args: cobra.ExactArgs(1),
	RunE: runSSHCert,
}

func init() {
	rootCmd.AddCommand(sshCmd)
	sshCmd.AddCommand(sshCertCmd)

	sshCmd.Flags().SetInterspersed(false)

	for _, cmd := range []*cobra.Command{sshCmd, sshCertCmd} {
		cmd.Flags().StringVarP(&sshLogin, "login", "l", "", "account to log in as (default: USER@, else the entry's ssh.user)")
		cmd.Flags().StringVar(&sshLifetime, "lifetime", "", "certificate lifetime, such as 5m (default: the entry's ssh.lifetime, else 1h; at most 5m with a subject token command)")
	}

	sshCmd.Flags().BoolVarP(&sshTTY, "tty", "t", false, "ask for a remote terminal even when running a command")
}

func runSSH(cmd *cobra.Command, args []string) error {
	ctx := commandContext(cmd)

	target, err := resolveSSHTarget(ctx, cmd.ErrOrStderr(), args[0])
	if err != nil {
		return err
	}

	files, err := target.ensureCertificate(ctx)
	if err != nil {
		return err
	}

	tty := sshTTY || (len(args) == 1 && term.IsTerminal(int(os.Stdin.Fd())))

	code, err := target.run(ctx, files, strings.Join(args[1:], " "), tty, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	if code != 0 {
		os.Exit(code)
	}

	return nil
}

func runSSHCert(cmd *cobra.Command, args []string) error {
	ctx := commandContext(cmd)

	target, err := resolveSSHTarget(ctx, cmd.ErrOrStderr(), args[0])
	if err != nil {
		return err
	}

	files, err := target.ensureCertificate(ctx)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintln(cmd.OutOrStdout(), files.key)

	return nil
}

type sshTarget struct {
	user     string
	host     string
	lifetime string
	ssh      access.SSH
	session  *session
}

type sshFiles struct {
	key            string
	cert           string
	knownHosts     string
	jumpKnownHosts string
}

func (t *sshTarget) principal() string {
	return t.user + "@" + t.host
}

func resolveSSHTarget(ctx context.Context, prompt io.Writer, destination string) (*sshTarget, error) {
	name, host, hasUser := strings.Cut(destination, "@")
	if !hasUser {
		name, host = "", destination
	}

	host = strings.ToLower(host)
	if !access.ValidHostname(host) {
		return nil, fmt.Errorf("destination %q: %q is not a host name", destination, host)
	}

	if !strings.Contains(host, ".") {
		return nil, fmt.Errorf("destination %q has no domain: use HOST.DOMAIN", destination)
	}

	entries, local, err := loadAccessList(ctx, prompt)
	if err != nil {
		return nil, err
	}

	entry, domain, err := sshEntryFor(entries, host)
	if err != nil {
		return nil, err
	}

	if err := pinSSHDomains([]access.Entry{entry}, entries, domain, localDestinationsOf(local), false, "panda ssh setup --"+acceptChangesFlag); err != nil {
		return nil, err
	}

	envCommand := os.Getenv(subjectTokenCommandEnv)
	if envCommand != "" && !entry.Local {
		return nil, fmt.Errorf("$%s only runs for issuers in your access config: add issuer %s with client %s to the access section of config.user.yaml to reach %s",
			subjectTokenCommandEnv, entry.IssuerURL, entry.ClientID, host)
	}

	if sshLogin != "" {
		name = sshLogin
	}

	if name == "" {
		name = entry.SSH.User
	}

	if name == "" {
		current, err := user.Current()
		if err != nil {
			return nil, fmt.Errorf("no account to log in as: pass -l USER: %w", err)
		}

		name = current.Username
	}

	if !access.ValidAccount(name) {
		return nil, fmt.Errorf("%q is not an account name: use letters, digits, '.', '_' and '-', or pass -l USER", name)
	}

	if entry.SSH.Jump != "" && entry.SSH.JumpHostKey == "" {
		return nil, fmt.Errorf("the access entry for %s has no ssh.jump_host_key, so panda can't check the jump host %s", host, entry.SSH.Jump)
	}

	s := entrySession(entry, envCommand, prompt, true)

	lifetime, err := sshCertLifetime(sshLifetime, entry.SSH.Lifetime, s.subjectCommand != "")
	if err != nil {
		return nil, err
	}

	return &sshTarget{
		user:     name,
		host:     host,
		lifetime: lifetime,
		ssh:      *entry.SSH,
		session:  s,
	}, nil
}

func sshCertLifetime(flag, configured string, agent bool) (string, error) {
	if flag != "" {
		if d, err := time.ParseDuration(flag); err != nil || d <= 0 {
			return "", fmt.Errorf("--lifetime %q is not a positive duration", flag)
		}

		return flag, nil
	}

	lifetime := sshPeopleLifetime.String()
	if configured != "" {
		lifetime = configured
	}

	d, err := time.ParseDuration(lifetime)
	if err != nil || d <= 0 {
		return "", fmt.Errorf("ssh.lifetime %q is not a positive duration", lifetime)
	}

	if agent && d > sshAgentLifetime {
		return sshAgentLifetime.String(), nil
	}

	return lifetime, nil
}

func sshEntryFor(entries []access.Entry, host string) (access.Entry, string, error) {
	var domains []string

	for _, entry := range entries {
		if entry.SSH == nil {
			continue
		}

		for _, domain := range entry.SSH.Domains {
			if strings.HasSuffix(host, "."+strings.ToLower(domain)) {
				return entry, strings.ToLower(domain), nil
			}

			domains = append(domains, domain)
		}
	}

	if len(domains) == 0 {
		return access.Entry{}, "", errors.New("no access entry has SSH settings: sign in with 'panda auth login' so the proxy can list them, " +
			"or add an ssh block to the access section of config.user.yaml")
	}

	return access.Entry{}, "", fmt.Errorf("no access entry handles %s; SSH domains: %s", host, strings.Join(domains, ", "))
}

func (t *sshTarget) ensureCertificate(ctx context.Context) (sshFiles, error) {
	dir, err := sshCacheDir(t.ssh.CAURL)
	if err != nil {
		return sshFiles{}, err
	}

	files := sshFiles{
		key:            filepath.Join(dir, t.principal()),
		cert:           filepath.Join(dir, t.principal()+"-cert.pub"),
		knownHosts:     sshKnownHostsPath(),
		jumpKnownHosts: filepath.Join(dir, "jump_known_hosts"),
	}

	for _, path := range []string{dir, filepath.Dir(files.knownHosts)} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			return sshFiles{}, err
		}
	}

	if t.ssh.Jump != "" {
		if err := writeJumpKnownHosts(files.jumpKnownHosts, t.ssh); err != nil {
			return sshFiles{}, err
		}
	}

	unlock, _, err := lockFile(files.key+".lock", true)
	if err != nil {
		return sshFiles{}, err
	}
	defer unlock()

	if cert := loadSSHCertificate(files.key, files.cert, t.principal(), t.cacheKey()); cert != nil && time.Until(certExpiry(cert)) > sshCertMinValidity {
		return files, nil
	}

	tokens, err := t.session.Exchange(ctx, t.ssh.Audience)
	if err != nil {
		return sshFiles{}, fmt.Errorf("getting a token for the SSH CA: %w", err)
	}

	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return sshFiles{}, err
	}

	key, err := ssh.NewPublicKey(public)
	if err != nil {
		return sshFiles{}, err
	}

	cert, err := signSSHCertificate(ctx, t.ssh.CAURL, tokens.AccessToken, key, t.principal(), t.lifetime)
	if err != nil {
		return sshFiles{}, err
	}

	block, err := ssh.MarshalPrivateKey(private, t.principal())
	if err != nil {
		return sshFiles{}, err
	}

	if err := writeFileAtomic(files.key, pem.EncodeToMemory(block)); err != nil {
		return sshFiles{}, fmt.Errorf("writing SSH key: %w", err)
	}

	if err := writeFileAtomic(files.cert, []byte(cert.Type()+" "+base64.StdEncoding.EncodeToString(cert.Marshal())+" "+t.cacheKey()+"\n")); err != nil {
		return sshFiles{}, fmt.Errorf("writing SSH certificate: %w", err)
	}

	removeExpiredSSHCertificates(dir)

	return files, nil
}

func (t *sshTarget) cacheKey() string {
	return "panda-" + store.CredentialNamespaceKey(t.session.issuer, t.session.clientID, t.session.source())
}

func sshCacheDir(caURL string) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("finding cache directory: %w", err)
	}

	return filepath.Join(dir, "panda", "ssh", store.CredentialNamespaceKey(caURL, "", "")), nil
}

func sshKnownHostsPath() string {
	return filepath.Join(configpath.DefaultConfigDir(), "ssh_known_hosts")
}

func loadSSHCertificate(keyPath, certPath, principal, cacheKey string) *ssh.Certificate {
	data, err := os.ReadFile(certPath)
	if err != nil {
		return nil
	}

	parsed, comment, _, _, err := ssh.ParseAuthorizedKey(data)
	if err != nil || comment != cacheKey {
		return nil
	}

	cert, ok := parsed.(*ssh.Certificate)
	if !ok || cert.CertType != ssh.UserCert || !slices.Equal(cert.ValidPrincipals, []string{principal}) ||
		time.Now().Before(time.Unix(int64(min(cert.ValidAfter, math.MaxInt64)), 0)) {
		return nil
	}

	keyData, err := os.ReadFile(keyPath)
	if err != nil {
		return nil
	}

	signer, err := ssh.ParsePrivateKey(keyData)
	if err != nil || !bytes.Equal(signer.PublicKey().Marshal(), cert.Key.Marshal()) {
		return nil
	}

	return cert
}

func certExpiry(cert *ssh.Certificate) time.Time {
	return time.Unix(int64(min(cert.ValidBefore, math.MaxInt64)), 0)
}

func removeExpiredSSHCertificates(dir string) {
	certs, _ := filepath.Glob(filepath.Join(dir, "*-cert.pub"))

	for _, certPath := range certs {
		data, err := os.ReadFile(certPath)
		if err != nil {
			continue
		}

		parsed, _, _, _, err := ssh.ParseAuthorizedKey(data)
		cert, ok := parsed.(*ssh.Certificate)

		if err != nil || !ok || time.Now().Before(certExpiry(cert)) {
			continue
		}

		key := strings.TrimSuffix(certPath, "-cert.pub")

		unlock, locked, err := lockFile(key+".lock", false)
		if err != nil || !locked {
			continue
		}

		_ = os.Remove(key)
		_ = os.Remove(certPath)

		unlock()
	}
}

type sshSignRequest struct {
	PublicKey   []byte   `json:"publicKey"`
	OTT         string   `json:"ott"`
	CertType    string   `json:"certType"`
	Principals  []string `json:"principals"`
	ValidBefore string   `json:"validBefore,omitempty"`
}

func signSSHCertificate(ctx context.Context, caURL, token string, key ssh.PublicKey, principal, lifetime string) (*ssh.Certificate, error) {
	body, err := json.Marshal(sshSignRequest{
		PublicKey:   key.Marshal(),
		OTT:         token,
		CertType:    "user",
		Principals:  []string{principal},
		ValidBefore: lifetime,
	})
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, sshSignTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(caURL, "/")+"/1.0/ssh/sign", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := sshCAClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("asking the SSH CA at %s: %w", caURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
	case http.StatusUnauthorized:
		return nil, fmt.Errorf("the SSH CA at %s rejected the token: %s", caURL, caMessage(data))
	case http.StatusForbidden:
		requested := "a certificate for " + principal
		if lifetime != "" {
			requested += " valid for " + lifetime
		}

		return nil, fmt.Errorf("the SSH CA at %s refused %s: %s", caURL, requested, caMessage(data))
	default:
		return nil, fmt.Errorf("the SSH CA at %s returned status %d: %s", caURL, resp.StatusCode, caMessage(data))
	}

	var signed struct {
		Certificate string `json:"crt"`
	}

	if err := json.Unmarshal(data, &signed); err != nil {
		return nil, fmt.Errorf("reading the SSH CA's response: %w", err)
	}

	raw, err := base64.StdEncoding.DecodeString(signed.Certificate)
	if err != nil {
		return nil, fmt.Errorf("reading the SSH CA's certificate: %w", err)
	}

	parsed, err := ssh.ParsePublicKey(raw)
	if err != nil {
		return nil, fmt.Errorf("reading the SSH CA's certificate: %w", err)
	}

	cert, ok := parsed.(*ssh.Certificate)
	if !ok || cert.CertType != ssh.UserCert || !bytes.Equal(cert.Key.Marshal(), key.Marshal()) ||
		!slices.Equal(cert.ValidPrincipals, []string{principal}) {
		return nil, fmt.Errorf("the SSH CA at %s returned something other than a user certificate for this key and %s", caURL, principal)
	}

	return cert, nil
}

var sshCAClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func caMessage(body []byte) string {
	var parsed struct {
		Message string `json:"message"`
	}

	if json.Unmarshal(body, &parsed) == nil && parsed.Message != "" {
		return printable(parsed.Message)
	}

	return printable(strings.TrimSpace(string(body)))
}

func writeJumpKnownHosts(path string, settings access.SSH) error {
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(settings.JumpHostKey))
	if err != nil {
		return fmt.Errorf("ssh.jump_host_key %q: %w", settings.JumpHostKey, err)
	}

	_, host, port := parseJump(settings.Jump)
	line := knownhosts.Line([]string{knownhosts.Normalize(net.JoinHostPort(host, port))}, key) + "\n"

	if current, err := os.ReadFile(path); err == nil && string(current) == line {
		return nil
	}

	return writeFileAtomic(path, []byte(line))
}

func parseJump(jump string) (user, host, port string) {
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

// The jump hop is a ProxyCommand rather than ProxyJump: the ssh that ProxyJump
// starts gets neither -i nor -o, and the jump host needs the target's
// certificate.
func proxyCommand(jump string, files sshFiles) string {
	user, host, port := parseJump(jump)

	destination := host
	if user != "" {
		destination = user + "@" + host
	}

	return strings.Join([]string{
		"ssh", "-W", "%h:%p", "-p", shellQuote(port),
		"-i", shellQuote(files.key),
		"-o", shellQuote("CertificateFile=" + sshQuote(files.cert)),
		"-o", "IdentitiesOnly=yes",
		"-o", "StrictHostKeyChecking=yes",
		"-o", shellQuote("UserKnownHostsFile=" + sshQuote(files.jumpKnownHosts)),
		"-o", "GlobalKnownHostsFile=/dev/null",
		shellQuote(destination),
	}, " ")
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9@%+=:,./_-]+$`)

func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}

	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sshQuote(s string) string {
	if strings.ContainsAny(s, " \t") {
		return `"` + s + `"`
	}

	return s
}
