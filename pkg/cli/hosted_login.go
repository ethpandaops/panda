package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/ethpandaops/panda/pkg/auth/client"
	"github.com/ethpandaops/panda/pkg/auth/store"
	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/configpath"
)

const (
	serverAuthHosted = "hosted"
	hostedClientID   = "panda-agent"
	hostedAgentName  = "panda CLI"
)

var hostedScopes = []string{"panda", "offline_access"}

type serverTarget struct {
	url        string
	hosted     bool
	configPath string
}

func loadServerTarget() (serverTarget, error) {
	cfg, err := config.LoadClient(cfgFile)
	if err != nil {
		return serverTarget{}, fmt.Errorf("loading config: %w", err)
	}

	target := serverTarget{url: strings.TrimRight(cfg.ServerURL(), "/"), configPath: cfg.Path()}

	if auth := cfg.Server.Auth; auth != nil {
		if configpath.FromWorkingDirectory(cfgFile) {
			return serverTarget{}, fmt.Errorf("panda refuses the server.auth section of %s, which is relative to the working directory: "+
				"name the config with --config or $PANDA_CONFIG, or keep it in ~/.config/panda with HOME set", cfg.Path())
		}

		if auth.Mode != serverAuthHosted {
			return serverTarget{}, fmt.Errorf("server.auth.mode %q in %s is not one panda knows; use %q to sign in to hosted panda, or remove server.auth",
				auth.Mode, cfg.Path(), serverAuthHosted)
		}

		parsed, err := url.Parse(target.url)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && !isLoopbackHost(parsed.Hostname())) {
			return serverTarget{}, fmt.Errorf("server.url %q in %s must be an https URL for hosted panda, so your sign-in never crosses the network in the clear",
				target.url, cfg.Path())
		}

		target.hosted = true
	}

	return target, nil
}

func (t serverTarget) hostedClient() client.Client {
	return client.New(log, t.hostedClientConfig())
}

func (t serverTarget) hostedClientConfig() client.Config {
	return client.Config{
		IssuerURL:           t.url,
		ClientID:            hostedClientID,
		Scopes:              hostedScopes,
		DeviceParams:        url.Values{"agent_name": {hostedAgentName}},
		SameOriginEndpoints: true,
	}
}

func (t serverTarget) hostedLogin() store.Store {
	return store.New(log, store.Config{
		Path:       filepath.Join(configpath.DefaultConfigDir(), "logins", store.CredentialNamespaceKey(t.url, hostedClientID, "")+".json"),
		IssuerURL:  t.url,
		ClientID:   hostedClientID,
		AuthClient: t.hostedClient(),
	})
}

func hostedRoute(path string) bool {
	return path == "/health" || path == "/api/v2/search" || path == catalogPath ||
		strings.HasPrefix(path, "/api/v2/operations/") || strings.HasPrefix(path, "/upload/")
}

func hostedBearer(path string) bool {
	return strings.HasPrefix(path, "/api/v2/")
}

type hostedRouteError struct {
	url  string
	path string
}

func (e *hostedRouteError) Error() string {
	return fmt.Sprintf("this command needs a panda server you run yourself, and %s is hosted panda (server.auth.mode: hosted), "+
		"which runs only the operations your connection allows; it does not serve %s", e.url, e.path)
}

type hostedModeNeededError struct {
	url        string
	configPath string
}

func (e *hostedModeNeededError) Error() string {
	return fmt.Sprintf("%s is hosted panda, which runs only for a connection you approve; "+
		"set auth.mode: hosted under server in %s, then run 'panda auth login'", e.url, e.configPath)
}

func (t serverTarget) hostedButNotConfigured(ctx context.Context, path string, resp *http.Response) bool {
	if t.hosted {
		return false
	}

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer ")
	case resp.StatusCode == http.StatusNotFound && strings.HasPrefix(path, "/api/v1/auth/"):
		return servesProtectedResourceMetadata(ctx, t.url)
	default:
		return false
	}
}

func servesProtectedResourceMetadata(ctx context.Context, baseURL string) bool {
	ctx, cancel := context.WithTimeout(ctx, authHintTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/.well-known/oauth-protected-resource", nil)
	if err != nil {
		return false
	}

	resp, err := serverHTTP.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()

	var metadata struct {
		Resource string `json:"resource"`
	}

	return resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&metadata) == nil && metadata.Resource != ""
}

type hostedSignInError struct {
	url string
	err error
}

func (e *hostedSignInError) Error() string {
	return fmt.Sprintf("not signed in to hosted panda at %s (%v); run 'panda auth login'", e.url, e.err)
}

func (e *hostedSignInError) Unwrap() error { return e.err }

func (t serverTarget) authorize(req *http.Request, path string) error {
	if !t.hosted {
		return nil
	}

	if !hostedRoute(path) {
		return &hostedRouteError{url: t.url, path: path}
	}

	if !hostedBearer(path) {
		return nil
	}

	token, err := t.hostedLogin().GetAccessToken()
	if err != nil {
		return &hostedSignInError{url: t.url, err: err}
	}

	req.Header.Set("Authorization", "Bearer "+token)

	return nil
}

func hostedSignIn(ctx context.Context, t serverTarget, openInBrowser bool, out io.Writer) error {
	device := t.hostedClient()

	auth, err := device.BeginDeviceLogin(ctx)
	if err != nil {
		return fmt.Errorf("starting sign-in at %s: %w", t.url, err)
	}

	verify := auth.VerificationURIComplete
	if verify == "" {
		verify = auth.VerificationURI
	}

	if !t.sameOrigin(verify) {
		return fmt.Errorf("hosted panda at %s sent a sign-in page on another site; panda signs in only on the server's own address", t.url)
	}

	_, _ = fmt.Fprintf(out, "Sign in to hosted panda at %s and approve this panda.\n"+
		"Open %s and confirm the code %s.\n"+
		"You choose there what panda may do; it gets exactly that and nothing the server's own account can do.\n",
		printable(t.url), printable(verify), printable(auth.UserCode))

	if openInBrowser {
		openSignInURL(out, verify)
	}

	_, _ = fmt.Fprintln(out, "Waiting for approval...")

	if auth.ExpiresIn > 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, time.Duration(auth.ExpiresIn)*time.Second)
		defer cancel()
	}

	tokens, err := device.PollDeviceLogin(ctx, auth)
	if err != nil {
		return fmt.Errorf("signing in: %w", err)
	}

	login := t.hostedLogin()

	if previous, err := login.Load(); err == nil && previous != nil && previous.RefreshToken != "" {
		if err := client.Revoke(ctx, log, t.hostedClientConfig(), previous.RefreshToken); err != nil {
			log.WithError(err).Debug("Could not revoke the previous hosted connection")
		}
	}

	if err := login.Clear(); err != nil {
		return fmt.Errorf("replacing the stored sign-in: %w", err)
	}

	if err := login.Save(tokens); err != nil {
		return fmt.Errorf("saving the sign-in: %w", err)
	}

	forgetCachedCatalog(t.url)

	_, _ = fmt.Fprintln(out, "Signed in. panda now runs operations on hosted panda as the connection you approved.")

	return nil
}

func (t serverTarget) sameOrigin(target string) bool {
	server, err := url.Parse(t.url)
	if err != nil {
		return false
	}

	u, err := url.Parse(target)

	return err == nil && u.Scheme == server.Scheme && u.Host == server.Host
}

func hostedSignOut(ctx context.Context, t serverTarget, out io.Writer) error {
	login := t.hostedLogin()

	tokens, err := login.Load()
	if err != nil || tokens == nil {
		_, _ = fmt.Fprintf(out, "Not signed in to hosted panda at %s.\n", printable(t.url))

		return nil
	}

	var revokeErr error
	if tokens.RefreshToken != "" {
		revokeErr = client.Revoke(ctx, log, t.hostedClientConfig(), tokens.RefreshToken)
	}

	if err := login.Clear(); err != nil {
		return fmt.Errorf("removing the stored sign-in: %w", err)
	}

	forgetCachedCatalog(t.url)

	if revokeErr != nil {
		return fmt.Errorf("removed the stored sign-in, but hosted panda did not confirm it ended the connection (%w); "+
			"remove it on your connections page at %s", revokeErr, t.url)
	}

	_, _ = fmt.Fprintln(out, "Signed out of hosted panda and ended its connection.")

	return nil
}

func hostedStatus(t serverTarget, out io.Writer) {
	login := t.hostedLogin()

	_, _ = fmt.Fprintf(out, "Server: %s (hosted panda)\n", printable(t.url))
	_, _ = fmt.Fprintf(out, "Credentials: %s\n", printable(login.Path()))

	tokens, err := login.Load()

	switch {
	case err != nil || tokens == nil:
		_, _ = fmt.Fprintln(out, "Status: Not signed in; run 'panda auth login'")
	case tokens.RefreshToken != "":
		_, _ = fmt.Fprintln(out, "Status: Signed in (panda refreshes the connection's token as it needs to)")
	case time.Now().Before(tokens.ExpiresAt):
		_, _ = fmt.Fprintf(out, "Status: Signed in until %s, without a refresh token\n", tokens.ExpiresAt.Format(time.RFC3339))
	default:
		_, _ = fmt.Fprintln(out, "Status: Expired; run 'panda auth login'")
	}
}
