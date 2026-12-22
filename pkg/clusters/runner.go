package clusters

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
	"golang.org/x/crypto/ssh"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/kubectl"
	"github.com/ethpandaops/panda/pkg/sshaccess"
)

const (
	// DefaultTimeout is how long a command runs when the caller names no limit.
	DefaultTimeout = 30 * time.Second
	// MaxTimeout is the longest limit a caller may name.
	MaxTimeout = 90 * time.Second

	maxPerPerson       = 4
	maxTotal           = 16
	maxOutput          = 48 << 10
	maxCommand         = 8 << 10
	maxLoggedTarget    = 512
	certificateLife    = "5m"
	kubectlFetchBudget = 2 * time.Minute
)

var (
	// ErrInvalid means the command names something the server doesn't have or
	// isn't one it runs.
	ErrInvalid = errors.New("invalid command")
	// ErrBusy means too many commands are running already.
	ErrBusy = errors.New("too many commands are running; wait for one to finish")
	// ErrRefused means a policy outside panda refused the command.
	ErrRefused = errors.New("refused")
	// ErrUnavailable means the command could not be run. The log has the reason.
	ErrUnavailable = errors.New("the command could not be run")
)

// SignInRequired says that the person must approve something at URL first.
type SignInRequired struct{ URL string }

func (e *SignInRequired) Error() string {
	return "your person needs to approve cluster access for this connection. " +
		"Ask them to open " + e.URL + " and then run this again"
}

// Caller is the connection a command runs for.
type Caller struct {
	Principal  string
	Username   string
	Connection string
	// Token returns a new token for audience that names the connection's agent.
	Token func(ctx context.Context, audience string) (string, error)
}

// Output is what a command printed and how it ended.
type Output struct {
	ExitCode  int
	Stdout    string
	Stderr    string
	Truncated bool
	TimedOut  bool
	RanAs     string
}

// Runner runs commands within the server's limits and logs each one.
type Runner struct {
	cfg        Config
	log        logrus.FieldLogger
	knownHosts string

	mu      sync.Mutex
	running map[string]int
	total   int

	binaryMu sync.Mutex
	binary   string
}

// New returns a runner for cfg that keeps the host keys it has seen in dir.
func New(log logrus.FieldLogger, cfg Config, dir string) *Runner {
	return &Runner{
		cfg:        cfg,
		log:        log.WithField("component", "clusters"),
		knownHosts: filepath.Join(dir, "ssh_known_hosts"),
		running:    map[string]int{},
	}
}

// Prepare fetches kubectl, so that the first command doesn't wait for it.
func (r *Runner) Prepare(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, kubectlFetchBudget)
	defer cancel()

	if _, err := r.kubectlBinary(ctx); err != nil {
		r.log.WithError(err).Warn("Could not get kubectl yet; the next command tries again")
	}
}

// Kubernetes lists the names of the clusters kubectl reaches.
func (r *Runner) Kubernetes() []string {
	names := make([]string, len(r.cfg.Kubernetes))
	for i, cluster := range r.cfg.Kubernetes {
		names[i] = cluster.Name
	}

	return names
}

// SSHDomains lists the domains whose hosts SSH reaches.
func (r *Runner) SSHDomains() []string {
	if r.cfg.SSH == nil {
		return nil
	}

	return slices.Clone(r.cfg.SSH.Domains)
}

// Refuse logs a command that is not run because of reason, and returns reason.
func (r *Runner) Refuse(caller Caller, kind, target string, command []string, reason error) error {
	r.entry(caller, kind, target, command).WithError(reason).Warn("Cluster command refused")

	return reason
}

func (r *Runner) entry(caller Caller, kind, target string, command []string) logrus.FieldLogger {
	words, _ := json.Marshal(command)

	return r.log.WithFields(logrus.Fields{
		"command_id": rand.Text(), "person": caller.Username, "principal": caller.Principal, "connection": caller.Connection,
		"kind": kind, "target": truncate(target, maxLoggedTarget), "command": truncate(string(words), maxCommand),
	})
}

func truncate(s string, limit int) string {
	return strings.ToValidUTF8(s[:min(len(s), limit)], "")
}

// Kubectl runs command against the cluster named name.
func (r *Runner) Kubectl(ctx context.Context, caller Caller, name string, command kubectl.Command, timeout time.Duration) (Output, error) {
	i := slices.IndexFunc(r.cfg.Kubernetes, func(cluster access.Cluster) bool { return cluster.Name == name })
	if i < 0 {
		return Output{}, r.Refuse(caller, "kubectl", name, command.Args(),
			fmt.Errorf("%w: no cluster %q; the clusters are %s", ErrInvalid, name, strings.Join(r.Kubernetes(), ", ")))
	}

	cluster := r.cfg.Kubernetes[i]

	return r.run(ctx, caller, job{
		kind: "kubectl", target: name, command: command.Args(), audience: cluster.Audience, timeout: timeout,
		exec: func(ctx context.Context, token string, stdout, stderr io.Writer) (int, error) {
			binary, err := r.kubectlBinary(ctx)
			if err != nil {
				return 0, fmt.Errorf("getting kubectl: %w", err)
			}

			return command.Run(ctx, binary, kubectl.Server{
				URL: cluster.Server, CertificateAuthorityData: cluster.CertificateAuthorityData, Token: token,
			}, stdout, stderr)
		},
	})
}

// SSH runs command in the login shell of host in domain.
func (r *Runner) SSH(ctx context.Context, caller Caller, domain, host, command string, timeout time.Duration) (Output, error) {
	refuse := func(format string, args ...any) (Output, error) {
		return Output{}, r.Refuse(caller, "ssh", host+"."+domain, []string{command}, fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...))
	}

	if !slices.Contains(r.SSHDomains(), domain) {
		return refuse("no hosts in %q; SSH reaches hosts in %s", domain, strings.Join(r.SSHDomains(), ", "))
	}

	target := sshaccess.Target{User: r.cfg.SSH.User, Host: strings.ToLower(host + "." + domain), SSH: *r.cfg.SSH}
	if !access.ValidHostname(target.Host) {
		return refuse("%q is not a host name", host)
	}

	if strings.TrimSpace(command) == "" {
		return refuse("the command is empty, and there is no terminal for a shell")
	}

	return r.run(ctx, caller, job{
		kind: "ssh", target: target.Principal(), command: []string{command}, audience: target.SSH.Audience, timeout: timeout,
		exec: func(ctx context.Context, token string, stdout, stderr io.Writer) (int, error) {
			return r.runSSH(ctx, target, token, command, stdout, stderr)
		},
	})
}

type job struct {
	kind     string
	target   string
	command  []string
	audience string
	timeout  time.Duration
	exec     func(ctx context.Context, token string, stdout, stderr io.Writer) (int, error)
}

func (r *Runner) run(ctx context.Context, caller Caller, j job) (Output, error) {
	size := 0
	for _, word := range j.command {
		size += len(word) + 1
	}

	if size > maxCommand {
		return Output{}, r.Refuse(caller, j.kind, j.target, j.command, fmt.Errorf("%w: the command is longer than %d bytes", ErrInvalid, maxCommand))
	}

	if j.timeout <= 0 {
		j.timeout = DefaultTimeout
	}

	release, err := r.acquire(caller.Principal)
	if err != nil {
		return Output{}, r.Refuse(caller, j.kind, j.target, j.command, err)
	}
	defer release()

	limited, cancel := context.WithTimeout(ctx, min(j.timeout, MaxTimeout))
	defer cancel()

	log := r.entry(caller, j.kind, j.target, j.command)

	token, err := caller.Token(limited, j.audience)
	if err != nil {
		log.WithError(err).Warn("Cluster command not run: no credential")

		var signIn *SignInRequired
		if errors.As(err, &signIn) {
			return Output{}, err
		}

		return Output{}, fmt.Errorf("%w: panda got no credential for %s", ErrUnavailable, j.target)
	}

	ranAs := agentName(token)
	log = log.WithField("ran_as", ranAs)
	log.Info("Cluster command started")

	started := time.Now()
	printed := &capture{left: maxOutput}
	code, err := j.exec(limited, token, printed.writer(&printed.stdout), printed.writer(&printed.stderr))
	log = log.WithField("duration_ms", time.Since(started).Milliseconds())

	output := printed.output()
	output.ExitCode, output.RanAs = code, ranAs

	if err != nil && limited.Err() != nil && ctx.Err() == nil {
		output.TimedOut, output.ExitCode, err = true, -1, nil
	}

	if err != nil {
		log.WithError(err).Warn("Cluster command failed")

		switch {
		case ctx.Err() != nil:
			return Output{}, ctx.Err()
		case errors.Is(err, sshaccess.ErrRefused):
			return Output{}, fmt.Errorf("%w: the SSH CA doesn't let this agent log in to %s", ErrRefused, j.target)
		default:
			return Output{}, fmt.Errorf("%w: could not reach %s", ErrUnavailable, j.target)
		}
	}

	log.WithFields(logrus.Fields{
		"exit_code": output.ExitCode, "timed_out": output.TimedOut, "truncated": output.Truncated,
	}).Info("Cluster command finished")

	return output, nil
}

func (r *Runner) acquire(principal string) (func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.total >= maxTotal || r.running[principal] >= maxPerPerson {
		return nil, ErrBusy
	}

	r.total++
	r.running[principal]++

	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()

		r.total--

		if r.running[principal]--; r.running[principal] == 0 {
			delete(r.running, principal)
		}
	}, nil
}

func (r *Runner) kubectlBinary(ctx context.Context) (string, error) {
	r.binaryMu.Lock()
	defer r.binaryMu.Unlock()

	if r.binary != "" {
		return r.binary, nil
	}

	binary, err := kubectl.Binary(ctx, io.Discard)
	if err != nil {
		return "", err
	}

	r.binary = binary

	return binary, nil
}

func (r *Runner) runSSH(ctx context.Context, target sshaccess.Target, token, command string, stdout, stderr io.Writer) (int, error) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return 0, err
	}

	key, err := ssh.NewSignerFromKey(private)
	if err != nil {
		return 0, err
	}

	cert, err := sshaccess.Sign(ctx, target.SSH.CAURL, token, key.PublicKey(), target.Principal(), certificateLife)
	if err != nil {
		return 0, err
	}

	signer, err := ssh.NewCertSigner(cert, key)
	if err != nil {
		return 0, err
	}

	client, err := target.Dial(ctx, signer, sshaccess.KnownHosts{Path: r.knownHosts, Notify: io.Discard})
	if err != nil {
		return 0, err
	}
	defer func() { _ = client.Close() }()

	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()

	session, err := client.NewSession()
	if err != nil {
		return 0, fmt.Errorf("opening a session on %s: %w", target.Host, err)
	}
	defer func() { _ = session.Close() }()

	session.Stdout, session.Stderr = stdout, stderr
	err = session.Run(command)

	var exit *ssh.ExitError

	switch {
	case errors.As(err, &exit):
		return exit.ExitStatus(), nil
	case err != nil && ctx.Err() != nil:
		return 0, ctx.Err()
	default:
		return 0, err
	}
}

type capture struct {
	mu             sync.Mutex
	left           int
	stdout, stderr bytes.Buffer
	truncated      bool
}

type captureWriter struct {
	*capture
	to *bytes.Buffer
}

func (c *capture) writer(to *bytes.Buffer) io.Writer {
	return captureWriter{capture: c, to: to}
}

func (w captureWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	kept := min(len(p), w.left)
	w.to.Write(p[:kept])
	w.left -= kept
	w.truncated = w.truncated || kept < len(p)

	return len(p), nil
}

func (c *capture) output() Output {
	c.mu.Lock()
	defer c.mu.Unlock()

	return Output{Stdout: c.stdout.String(), Stderr: c.stderr.String(), Truncated: c.truncated}
}

func agentName(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}

	var claims struct {
		Name string `json:"preferred_username"`
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(payload, &claims) != nil {
		return ""
	}

	return claims.Name
}
