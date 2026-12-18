package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

const defaultProxyAuthClientID = "panda"

const minLoginPollInterval = 2 * time.Second

const authHintTimeout = 3 * time.Second

var authCmd = &cobra.Command{
	GroupID: groupSetup,
	Use:     "auth",
	Short:   "Manage proxy authentication, or your sign-in to hosted panda",
	Long: `Manage the server's proxy authentication.

The server owns the proxy credentials: it performs the login, holds the tokens,
and refreshes them. These commands drive the running server over its API and
never read or write the proxy's credential files themselves, so a running
server is required.

When your config sets server.auth.mode to hosted, the server is hosted panda
and these commands manage your own sign-in to it instead: panda connects as a
connection you approve in your browser, keeps its token with your other panda
logins, and never signs the server in to a proxy.`,
}

var authLoginNoBrowser bool

var authLoginCmd = &cobra.Command{
	Use:   "login",
	Short: "Sign in to the proxy, and to the clusters and SSH hosts it lists",
	Long: `Sign the server in to the credential proxy, then sign in for the Kubernetes
clusters and SSH hosts the proxy lists for you.

The server runs the proxy's device login: open the URL panda prints, which it
opens in your browser unless --no-browser is set, and approve the code. The
server holds and refreshes the proxy tokens.

panda then reads the access list the proxy serves to signed-in users, with the
access section of your config applied. When it lists clusters or SSH hosts,
panda prints their destinations, pins them, and signs you in at their issuer,
in the same browser, unless it holds a sign-in there already or a subject
token command is set, so kubectl and ssh never wait on a browser. It names
every page before it opens it. It changes neither your kubeconfig nor your ssh
config: 'panda kube setup' and 'panda ssh setup' do that when you run them.

With server.auth.mode set to hosted, panda signs you in to hosted panda
instead: open the URL it prints, approve the code, and choose what this panda
may do. panda keeps the connection's token and refreshes it, and every command
runs with exactly the permissions you chose.`,
	Args: noArgs,
	RunE: runAuthLogin,
}

var authLogoutCmd = &cobra.Command{
	Use:   "logout",
	Short: "Remove the server's stored proxy credentials, or end your hosted panda sign-in",
	RunE:  runAuthLogout,
}

var authStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show the server's proxy authentication status, or your hosted panda sign-in",
	RunE:  runAuthStatus,
}

func init() {
	rootCmd.AddCommand(authCmd)
	authCmd.AddCommand(authLoginCmd)
	authCmd.AddCommand(authLogoutCmd)
	authCmd.AddCommand(authStatusCmd)

	authLoginCmd.Flags().BoolVar(&authLoginNoBrowser, "no-browser", false, "print sign-in URLs without opening a browser")
}

func runAuthLogin(cmd *cobra.Command, _ []string) error {
	ctx := commandContext(cmd)

	target, err := loadServerTarget()
	if err != nil {
		return err
	}

	if target.hosted {
		return hostedSignIn(ctx, target, !authLoginNoBrowser, cmd.OutOrStdout())
	}

	if err := authLogin(ctx, !authLoginNoBrowser); err != nil {
		return err
	}

	return signInForInfrastructure(ctx, !authLoginNoBrowser, cmd.OutOrStdout(), cmd.ErrOrStderr())
}

func signInForInfrastructure(ctx context.Context, openBrowser bool, stdout, stderr io.Writer) error {
	entries, local, err := loadAccessList(ctx, stderr)
	if err != nil {
		return err
	}

	var (
		clusters, domains []string
		signIns           []access.Entry
		envCommand        = os.Getenv(subjectTokenCommandEnv)
	)

	for _, entry := range entries {
		for _, cluster := range entry.Kubernetes {
			clusters = append(clusters, cluster.Name)
		}

		if entry.SSH != nil {
			domains = append(domains, entry.SSH.Domains...)
		}

		hasTargets := len(entry.Kubernetes) > 0 || (entry.SSH != nil && len(entry.SSH.Domains) > 0)
		if hasTargets && entrySession(entry, envCommand, stderr, openBrowser).subjectCommand == "" {
			signIns = append(signIns, entry)
		}
	}

	if len(clusters) == 0 && len(domains) == 0 {
		return nil
	}

	_, _ = fmt.Fprintln(stdout)

	if len(signIns) > 0 {
		_, _ = fmt.Fprintln(stdout, "panda pins these destinations and signs you in at their issuers:")
		printDestinations(stdout, signIns)
	}

	var errs []error

	signedIn := make(map[string]bool)
	localDestinations := localDestinationsOf(local)

	for _, entry := range signIns {
		s := entrySession(entry, envCommand, stderr, openBrowser)

		if err := pinClusters([]access.Entry{entry}, localDestinations, false, "panda kube setup --"+acceptChangesFlag); err != nil {
			errs = append(errs, err)

			continue
		}

		if err := pinSSHDomains([]access.Entry{entry}, "", localDestinations, false, "panda ssh setup --"+acceptChangesFlag); err != nil {
			errs = append(errs, err)

			continue
		}

		key := s.issuer + "\n" + s.clientID
		if signedIn[key] {
			continue
		}

		signedIn[key] = true

		if _, _, err := s.SubjectToken(ctx); err != nil {
			errs = append(errs, fmt.Errorf("signing in at %s: %w", s.issuer, err))
		}
	}

	if len(clusters) > 0 {
		_, _ = fmt.Fprintln(stdout, "Run 'panda kube setup' to add them to your kubeconfig.")
	}

	if len(domains) > 0 {
		_, _ = fmt.Fprintf(stdout, "Run 'panda ssh HOST.%s', or 'panda ssh setup' to reach them with plain ssh.\n", domains[0])
	}

	return errors.Join(errs...)
}

func authLogin(ctx context.Context, openInBrowser bool) error {
	var resp serverapi.AuthLoginResponse
	if err := serverPostJSON(ctx, "/api/v1/auth/login", nil, &resp); err != nil {
		return fmt.Errorf("starting login: %w", err)
	}

	if !resp.Enabled {
		fmt.Println("Proxy authentication is not enabled for the configured server.")

		return nil
	}

	fmt.Printf("\nTo authenticate, open:\n\n  %s\n\n", printable(resp.VerificationURI))
	fmt.Printf("and enter the code:\n\n  %s\n\n", printable(resp.UserCode))

	if resp.VerificationURIComplete != "" {
		fmt.Printf("(or open %s to skip entering the code)\n\n", printable(resp.VerificationURIComplete))
	}

	if openInBrowser {
		verify := resp.VerificationURIComplete
		if verify == "" {
			verify = resp.VerificationURI
		}

		openSignInURL(os.Stdout, verify)
	}

	fmt.Println("Waiting for authorization...")

	if resp.ExpiresIn > 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, time.Duration(resp.ExpiresIn+30)*time.Second)
		defer cancel()
	}

	interval := time.Duration(resp.Interval) * time.Second
	if interval < minLoginPollInterval {
		interval = minLoginPollInterval
	}

	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for authorization")
		case <-time.After(interval):
		}

		var state serverapi.AuthLoginStateResponse
		if err := serverGetJSON(ctx, "/api/v1/auth/login", nil, &state); err != nil {
			return fmt.Errorf("checking login status: %w", err)
		}

		switch state.State {
		case serverapi.AuthLoginAuthenticated:
			fmt.Println("Authenticated.")

			return nil
		case serverapi.AuthLoginError:
			return fmt.Errorf("login failed: %s", printable(state.Error))
		case serverapi.AuthLoginNone:
			return fmt.Errorf("login is no longer in progress")
		case serverapi.AuthLoginPending:
		}
	}
}

func runAuthLogout(cmd *cobra.Command, _ []string) error {
	target, err := loadServerTarget()
	if err != nil {
		return err
	}

	if target.hosted {
		return hostedSignOut(commandContext(cmd), target, cmd.OutOrStdout())
	}

	if err := serverPostJSON(commandContext(cmd), "/api/v1/auth/logout", nil, nil); err != nil {
		return fmt.Errorf("logging out: %w", err)
	}

	fmt.Println("Removed the server's stored credentials.")

	return nil
}

func runAuthStatus(cmd *cobra.Command, _ []string) error {
	target, err := loadServerTarget()
	if err != nil {
		return err
	}

	if target.hosted {
		hostedStatus(target, cmd.OutOrStdout())

		return nil
	}

	var st serverapi.AuthStatusResponse
	if err := serverGetJSON(commandContext(cmd), "/api/v1/auth/status", nil, &st); err != nil {
		return fmt.Errorf("getting auth status: %w", err)
	}

	if !st.Enabled {
		fmt.Println("Proxy authentication is not enabled for the configured server.")

		return nil
	}

	fmt.Printf("Issuer: %s\n", printable(st.IssuerURL))
	fmt.Printf("Client ID: %s\n", printable(st.ClientID))
	fmt.Printf("Resource: %s\n", printable(st.Resource))
	fmt.Printf("Credentials: %s\n", printable(st.CredentialsPath))

	switch {
	case !st.Authenticated:
		fmt.Println("Status: Not authenticated")

		return nil
	case st.ExpiresAt == nil:
		fmt.Println("Status: Authenticated")
	case st.Expired:
		fmt.Printf("Status: Expired (expired at %s)\n", st.ExpiresAt.Format(time.RFC3339))
	default:
		fmt.Printf("Status: Authenticated (expires in %s)\n", time.Until(*st.ExpiresAt).Round(time.Second))
		fmt.Printf("Expires at: %s\n", st.ExpiresAt.Format(time.RFC3339))
	}

	printRefreshTokenStatus(&st)

	return nil
}

func printRefreshTokenStatus(st *serverapi.AuthStatusResponse) {
	switch {
	case !st.RefreshTokenPresent:
		fmt.Println("Refresh token: none (session cannot auto-refresh; it ends when the access token expires)")
	case st.RefreshTokenIssuedAt == nil:
		fmt.Println("Refresh token: present (last rotation time unknown; the provider reused it on the last refresh)")
	default:
		fmt.Printf("Refresh token: present (last rotated %s ago, at %s)\n",
			time.Since(*st.RefreshTokenIssuedAt).Round(time.Second),
			st.RefreshTokenIssuedAt.Format(time.RFC3339),
		)
	}
}

func authRequiredHint(ctx context.Context, cmd *cobra.Command) string {
	if cmd == nil || topLevelCommand(cmd).GroupID == groupSetup {
		return ""
	}

	ctx, cancel := context.WithTimeout(ctx, authHintTimeout)
	defer cancel()

	var st serverapi.AuthStatusResponse
	if err := serverGetJSON(ctx, "/api/v1/auth/status", nil, &st); err != nil || !st.Enabled {
		return ""
	}

	switch {
	case !st.Authenticated:
		return "Tip: you are not signed in to the ethPandaOps proxy, which most panda commands need. " +
			"Run 'panda auth login' to sign in with GitHub; requests then run with the proxy's credentials, not your GitHub account's."
	case st.Expired && !st.RefreshTokenPresent:
		return "Tip: your ethPandaOps proxy session has expired. Run 'panda auth login' to sign in again."
	default:
		return ""
	}
}

func topLevelCommand(cmd *cobra.Command) *cobra.Command {
	for cmd.HasParent() && cmd.Parent().HasParent() {
		cmd = cmd.Parent()
	}

	return cmd
}
