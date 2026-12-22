package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/auth/client"
	"github.com/ethpandaops/panda/pkg/auth/store"
	"github.com/ethpandaops/panda/pkg/configpath"
)

const (
	subjectTokenCommandEnv = "PANDA_SUBJECT_TOKEN_COMMAND"
	subjectAudienceEnv     = "PANDA_SUBJECT_AUDIENCE"
	kubeExecInfoEnv        = "KUBERNETES_EXEC_INFO"
	kubeExecAPIVersion     = "client.authentication.k8s.io/v1"
	kubeRefreshBuffer      = 5 * time.Minute
)

var (
	kubeCluster        string
	kubeIssuer         string
	kubeAudience       string
	kubeClientID       string
	kubeScopes         []string
	kubeSubjectCommand string
)

var kubeCmd = &cobra.Command{
	GroupID: groupSetup,
	Use:     "kube",
	Short:   "Kubernetes credentials",
	Hidden:  true,
}

var kubeTokenCmd = &cobra.Command{
	Use:   "token",
	Short: "Print a Kubernetes credential, as kubectl's exec credential plugin",
	Long: `Print a Kubernetes ExecCredential for one cluster, for kubectl's exec
credential plugin.

panda gets a session token and exchanges it (RFC 8693) with the OAuth client
--client-id at --issuer for a token whose audience is --audience, the
cluster's client ID. The session token is the output of
--subject-token-command, run with ` + subjectAudienceEnv + ` set to --issuer,
which the command's token must carry as its audience. Without a command, panda
signs in with the device flow (RFC 8628) and keeps that login for this machine.
Exchanged tokens are cached and exchanged again past half their lifetime.

Example kubeconfig user:

  users:
    - name: example
      user:
        exec:
          apiVersion: client.authentication.k8s.io/v1
          command: panda
          args: [kube, token, --cluster, example, --issuer, https://id.example.com/, --client-id, panda, --audience, kubernetes-example]
          interactiveMode: Never
          provideClusterInfo: true

With --cluster, panda refuses when kubectl would send the token to a server
other than the one 'panda kube setup' pinned for that cluster.`,
	Args: noArgs,
	RunE: runKubeToken,
}

func init() {
	rootCmd.AddCommand(kubeCmd)
	kubeCmd.AddCommand(kubeTokenCmd)

	kubeTokenCmd.Flags().StringVar(&kubeCluster, "cluster", "", "cluster the token is for, whose pinned server kubectl must be sending it to")
	kubeTokenCmd.Flags().StringVar(&kubeIssuer, "issuer", "", "OIDC issuer URL of the exchanging client")
	kubeTokenCmd.Flags().StringVar(&kubeAudience, "audience", "", "client ID of the cluster the token is for")
	kubeTokenCmd.Flags().StringVar(&kubeClientID, "client-id", "", "OAuth client ID that exchanges the session token")
	kubeTokenCmd.Flags().StringSliceVar(&kubeScopes, "scope", []string{"openid"}, "scopes requested for the cluster token")
	kubeTokenCmd.Flags().StringVar(&kubeSubjectCommand, "subject-token-command", "",
		"shell command that prints the session token (default $"+subjectTokenCommandEnv+"); without one, panda uses the device flow")

	_ = kubeTokenCmd.MarkFlagRequired("issuer")
	_ = kubeTokenCmd.MarkFlagRequired("client-id")
	_ = kubeTokenCmd.MarkFlagRequired("audience")
}

func runKubeToken(cmd *cobra.Command, _ []string) error {
	if kubeCluster != "" {
		if err := checkClusterDestination(kubeCluster, execInfo().Spec.Cluster.Server, kubeAudience); err != nil {
			return err
		}
	}

	s := &session{
		issuer:         kubeIssuer,
		clientID:       kubeClientID,
		scopes:         kubeScopes,
		subjectCommand: cmp.Or(kubeSubjectCommand, os.Getenv(subjectTokenCommandEnv)),
		prompt:         cmd.ErrOrStderr(),
	}

	cachePath, err := kubeTokenCachePath(s, kubeAudience)
	if err != nil {
		return err
	}

	tokens := loadKubeToken(cachePath)
	if tokens == nil || client.ShouldRefresh(time.Now(), tokens.ExpiresAt, tokens.ExpiresIn, kubeRefreshBuffer, client.DefaultRefreshFraction) {
		if tokens, err = s.Exchange(commandContext(cmd), kubeAudience); err != nil {
			return err
		}

		if err := saveKubeToken(cachePath, tokens); err != nil {
			log.WithError(err).Warn("Could not cache the cluster token")
		}
	}

	return writeExecCredential(cmd.OutOrStdout(), tokens)
}

// session gets subject tokens for one sign-in, an issuer and client, and
// exchanges them (RFC 8693) for tokens with other audiences. With a subject
// token command it runs the command for every token and keeps nothing;
// without one it uses the device login it keeps for this machine.
type session struct {
	issuer         string
	clientID       string
	scopes         []string
	subjectCommand string
	prompt         io.Writer
	openBrowser    bool
}

// SubjectToken returns a token to exchange and its RFC 8693 type: the subject
// token command's output, or the stored device login, refreshed when it can
// be, or a new device login when it can't.
func (s *session) SubjectToken(ctx context.Context) (token, tokenType string, err error) {
	if s.subjectCommand != "" {
		token, err = s.runSubjectTokenCommand(ctx)

		return token, client.TokenTypeJWT, err
	}

	if token, err := s.logins().GetAccessToken(); err == nil {
		return token, client.TokenTypeAccessToken, nil
	}

	token, err = s.SignIn(ctx)

	return token, client.TokenTypeAccessToken, err
}

func openSignInURL(w io.Writer, target string) {
	if u, err := url.Parse(target); err == nil && u.Scheme == "https" && u.Host != "" {
		_, _ = fmt.Fprintf(w, "Opening %s in your browser.\n", printable(target))
		_ = openBrowser(target)
	}
}

// SignIn runs the device flow now, replaces the stored login with the new
// one, and returns its access token.
func (s *session) SignIn(ctx context.Context) (string, error) {
	device := s.deviceClient()

	auth, err := device.BeginDeviceLogin(ctx)
	if err != nil {
		return "", fmt.Errorf("starting device login: %w", err)
	}

	verify := auth.VerificationURIComplete
	if verify == "" {
		verify = auth.VerificationURI
	}

	_, _ = fmt.Fprintf(s.prompt, "panda needs a sign-in at %s.\n"+
		"Open %s and confirm the code %s.\n", printable(s.issuer), printable(verify), printable(auth.UserCode))

	if s.openBrowser {
		openSignInURL(s.prompt, verify)
	}

	_, _ = fmt.Fprintln(s.prompt, "Waiting for approval...")

	tokens, err := device.PollDeviceLogin(ctx, auth)
	if err != nil {
		return "", fmt.Errorf("device login: %w", err)
	}

	logins := s.logins()

	if err := logins.Clear(); err != nil {
		return "", fmt.Errorf("replacing device login: %w", err)
	}

	if err := logins.Save(tokens); err != nil {
		return "", fmt.Errorf("saving device login: %w", err)
	}

	return tokens.AccessToken, nil
}

// Exchange trades a subject token for a token whose audience is audience,
// without caching it. When the issuer refuses the stored device login, it
// signs in again and retries once.
func (s *session) Exchange(ctx context.Context, audience string) (*client.Tokens, error) {
	if s.subjectCommand == "" {
		if stored, err := s.logins().GetAccessToken(); err == nil {
			tokens, err := s.exchange(ctx, stored, client.TokenTypeAccessToken, audience)
			if err == nil || !strings.Contains(err.Error(), "invalid_grant") {
				return tokens, err
			}

			log.WithError(err).Debug("Issuer refused the device login; signing in again")

			subject, err := s.SignIn(ctx)
			if err != nil {
				return nil, err
			}

			return s.exchange(ctx, subject, client.TokenTypeAccessToken, audience)
		}
	}

	subject, subjectType, err := s.SubjectToken(ctx)
	if err != nil {
		return nil, err
	}

	return s.exchange(ctx, subject, subjectType, audience)
}

func (s *session) exchange(ctx context.Context, subject, subjectType, audience string) (*client.Tokens, error) {
	exchanger := client.New(log, client.Config{IssuerURL: s.issuer, ClientID: s.clientID, Scopes: s.scopes})

	return exchanger.ExchangeToken(ctx, client.TokenExchange{
		SubjectToken:     subject,
		SubjectTokenType: subjectType,
		Audience:         audience,
	})
}

func (s *session) deviceClient() client.Client {
	return client.New(log, client.Config{
		IssuerURL: s.issuer,
		ClientID:  s.clientID,
		Scopes:    []string{"openid", "offline_access"},
	})
}

func (s *session) logins() store.Store {
	return store.New(log, store.Config{
		Path:       filepath.Join(configpath.DefaultConfigDir(), "logins", store.CredentialNamespaceKey(s.issuer, s.clientID, "")+".json"),
		IssuerURL:  s.issuer,
		ClientID:   s.clientID,
		AuthClient: s.deviceClient(),
	})
}

func (s *session) source() string {
	if s.subjectCommand != "" {
		return "command\n" + s.subjectCommand
	}

	return "device"
}

func (s *session) runSubjectTokenCommand(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", s.subjectCommand)
	cmd.Env = append(os.Environ(), subjectAudienceEnv+"="+s.issuer)
	cmd.Stderr = os.Stderr

	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("subject token command failed: %w", err)
	}

	subject := strings.TrimSpace(string(out))
	if subject == "" {
		return "", errors.New("subject token command printed no token")
	}

	return subject, nil
}

func kubeTokenCachePath(s *session, audience string) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("finding cache directory: %w", err)
	}

	key := store.CredentialNamespaceKey(s.issuer, s.clientID, audience+"\n"+s.source())

	return filepath.Join(dir, "panda", "kube", key+".json"), nil
}

func loadKubeToken(path string) *client.Tokens {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}

	var tokens client.Tokens
	if json.Unmarshal(data, &tokens) != nil || tokens.AccessToken == "" {
		return nil
	}

	return &tokens
}

func saveKubeToken(path string, tokens *client.Tokens) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	data, err := json.Marshal(tokens)
	if err != nil {
		return err
	}

	return writeFileAtomic(path, data)
}

type kubeExecInfo struct {
	APIVersion string `json:"apiVersion"`
	Spec       struct {
		Cluster struct {
			Server string `json:"server"`
		} `json:"cluster"`
	} `json:"spec"`
}

func execInfo() kubeExecInfo {
	var info kubeExecInfo

	_ = json.Unmarshal([]byte(os.Getenv(kubeExecInfoEnv)), &info)

	return info
}

func writeExecCredential(w io.Writer, tokens *client.Tokens) error {
	apiVersion := kubeExecAPIVersion
	if info := execInfo(); info.APIVersion != "" {
		apiVersion = info.APIVersion
	}

	return json.NewEncoder(w).Encode(map[string]any{
		"apiVersion": apiVersion,
		"kind":       "ExecCredential",
		"status": map[string]any{
			"token":               tokens.AccessToken,
			"expirationTimestamp": tokens.ExpiresAt.UTC().Format(time.RFC3339),
		},
	})
}
