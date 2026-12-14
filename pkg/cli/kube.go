package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/auth/client"
	"github.com/ethpandaops/panda/pkg/auth/store"
)

const (
	subjectTokenCommandEnv = "PANDA_SUBJECT_TOKEN_COMMAND"
	subjectAudienceEnv     = "PANDA_SUBJECT_AUDIENCE"
	kubeExecInfoEnv        = "KUBERNETES_EXEC_INFO"
	kubeExecAPIVersion     = "client.authentication.k8s.io/v1"
	kubeRefreshBuffer      = 5 * time.Minute
)

var (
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
          args: [kube, token, --issuer, https://id.example.com/, --client-id, panda, --audience, kubernetes-example]
          interactiveMode: Never`,
	Args: noArgs,
	RunE: runKubeToken,
}

func init() {
	rootCmd.AddCommand(kubeCmd)
	kubeCmd.AddCommand(kubeTokenCmd)

	kubeTokenCmd.Flags().StringVar(&kubeIssuer, "issuer", "", "OIDC issuer URL of the exchanging client")
	kubeTokenCmd.Flags().StringVar(&kubeAudience, "audience", "", "client ID of the cluster the token is for")
	kubeTokenCmd.Flags().StringVar(&kubeClientID, "client-id", "", "OAuth client ID that exchanges the session token")
	kubeTokenCmd.Flags().StringSliceVar(&kubeScopes, "scope", []string{"openid"}, "scopes requested for the cluster token")
	kubeTokenCmd.Flags().StringVar(&kubeSubjectCommand, "subject-token-command", os.Getenv(subjectTokenCommandEnv),
		"shell command that prints the session token (default $"+subjectTokenCommandEnv+"); without one, panda uses the device flow")

	_ = kubeTokenCmd.MarkFlagRequired("issuer")
	_ = kubeTokenCmd.MarkFlagRequired("client-id")
	_ = kubeTokenCmd.MarkFlagRequired("audience")
}

func runKubeToken(cmd *cobra.Command, _ []string) error {
	ctx := commandContext(cmd)

	source := "device"
	if kubeSubjectCommand != "" {
		source = "command\n" + kubeSubjectCommand
	}

	cachePath, err := kubeTokenCachePath(source)
	if err != nil {
		return err
	}

	tokens := loadKubeToken(cachePath)
	if tokens == nil || client.ShouldRefresh(time.Now(), tokens.ExpiresAt, tokens.ExpiresIn, kubeRefreshBuffer, client.DefaultRefreshFraction) {
		if tokens, err = exchangeKubeToken(ctx, cmd.ErrOrStderr()); err != nil {
			return err
		}

		if err := saveKubeToken(cachePath, tokens); err != nil {
			log.WithError(err).Warn("Could not cache the cluster token")
		}
	}

	return writeExecCredential(cmd.OutOrStdout(), tokens)
}

func exchangeKubeToken(ctx context.Context, prompt io.Writer) (*client.Tokens, error) {
	exchanger := client.New(log, client.Config{IssuerURL: kubeIssuer, ClientID: kubeClientID, Scopes: kubeScopes})

	if kubeSubjectCommand != "" {
		subject, err := runSubjectTokenCommand(ctx)
		if err != nil {
			return nil, err
		}

		return exchanger.ExchangeToken(ctx, client.TokenExchange{
			SubjectToken:     subject,
			SubjectTokenType: client.TokenTypeJWT,
			Audience:         kubeAudience,
		})
	}

	device := client.New(log, client.Config{
		IssuerURL:         kubeIssuer,
		ClientID:          kubeClientID,
		Scopes:            []string{"openid", "offline_access"},
		PreferAccessToken: true,
	})
	logins := store.New(log, store.Config{IssuerURL: kubeIssuer, ClientID: kubeClientID, AuthClient: device})

	exchange := func(subject string) (*client.Tokens, error) {
		return exchanger.ExchangeToken(ctx, client.TokenExchange{
			SubjectToken:     subject,
			SubjectTokenType: client.TokenTypeAccessToken,
			Audience:         kubeAudience,
		})
	}

	if subject, err := logins.GetAccessToken(); err == nil {
		tokens, err := exchange(subject)
		if err == nil || !strings.Contains(err.Error(), "invalid_grant") {
			return tokens, err
		}

		log.WithError(err).Debug("Issuer refused the device login; signing in again")
	}

	subject, err := deviceLogin(ctx, device, logins, prompt)
	if err != nil {
		return nil, err
	}

	return exchange(subject)
}

func runSubjectTokenCommand(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", kubeSubjectCommand)
	cmd.Env = append(os.Environ(), subjectAudienceEnv+"="+kubeIssuer)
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

func deviceLogin(ctx context.Context, device client.Client, logins store.Store, prompt io.Writer) (string, error) {
	auth, err := device.BeginDeviceLogin(ctx)
	if err != nil {
		return "", fmt.Errorf("starting device login: %w", err)
	}

	verify := auth.VerificationURIComplete
	if verify == "" {
		verify = auth.VerificationURI
	}

	_, _ = fmt.Fprintf(prompt, "panda needs a sign-in at %s.\n"+
		"Open %s and confirm the code %s.\nWaiting for approval...\n", kubeIssuer, verify, auth.UserCode)

	tokens, err := device.PollDeviceLogin(ctx, auth)
	if err != nil {
		return "", fmt.Errorf("device login: %w", err)
	}

	if err := logins.Clear(); err != nil {
		return "", fmt.Errorf("replacing device login: %w", err)
	}

	if err := logins.Save(tokens); err != nil {
		return "", fmt.Errorf("saving device login: %w", err)
	}

	return tokens.AccessToken, nil
}

func kubeTokenCachePath(source string) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("finding cache directory: %w", err)
	}

	key := store.CredentialNamespaceKey(kubeIssuer, kubeClientID, kubeAudience+"\n"+source)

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

	tmp, err := os.CreateTemp(filepath.Dir(path), ".token-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()

		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	return os.Rename(tmp.Name(), path)
}

func writeExecCredential(w io.Writer, tokens *client.Tokens) error {
	apiVersion := kubeExecAPIVersion

	var info struct {
		APIVersion string `json:"apiVersion"`
	}

	if json.Unmarshal([]byte(os.Getenv(kubeExecInfoEnv)), &info) == nil && info.APIVersion != "" {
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
