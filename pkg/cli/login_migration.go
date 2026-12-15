package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"

	"github.com/ethpandaops/panda/internal/version"
	"github.com/ethpandaops/panda/pkg/auth/store"
	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/configpath"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

const (
	loginCheckFile    = "login-check"
	loginCheckTimeout = 5 * time.Second
)

// errProxyLoginUnknown means the proxy's advertised login could not be read,
// so whether the config is current is unknown and the check should run again.
var errProxyLoginUnknown = errors.New("proxy login settings unavailable")

type loginMigration struct {
	configPath string
	proxyURL   string
	oldIssuer  string
	newIssuer  string
}

// migrateProxyLogin compares the configured proxy login with the one the proxy
// advertises. When they differ it points the config's proxy auth at the
// advertised issuer, signs the running server out of the old issuer, and
// removes the old issuer's credential file. It returns nil when the config is
// already current or has no interactive proxy login.
func migrateProxyLogin(ctx context.Context) (*loginMigration, error) {
	configPath, err := configpath.ResolveAppConfigPath(cfgFile)
	if err != nil {
		var notFound *configpath.NotFoundError
		if errors.As(err, &notFound) {
			return nil, nil
		}

		return nil, err
	}

	if _, err := os.Stat(configPath); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	cfg, err := config.LoadWithUserOverrides(configPath)
	if err != nil {
		return nil, err
	}

	proxyCfg := cfg.Proxy
	if proxyCfg.Auth == nil || strings.TrimSpace(proxyCfg.Auth.Mode) == "client_credentials" {
		return nil, nil
	}

	fetchCtx, cancel := context.WithTimeout(ctx, loginCheckTimeout)
	defer cancel()

	advertised, err := fetchProxyAuth(fetchCtx, proxyCfg.URL)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errProxyLoginUnknown, err)
	}

	oldIssuer := proxyCfg.ResolvedAuthIssuerURL()
	if oldIssuer == strings.TrimRight(advertised.IssuerURL, "/") && proxyCfg.Auth.ClientID == advertised.ClientID {
		return nil, nil
	}

	if err := rewriteProxyAuth(configPath, advertised); err != nil {
		return nil, fmt.Errorf("updating proxy auth in %s: %w", configPath, err)
	}

	signOutServer(ctx, oldIssuer)

	oldCredentials := filepath.Join(filepath.Dir(configPath), "credentials",
		store.CredentialNamespaceKey(oldIssuer, proxyCfg.Auth.ClientID, proxyCfg.ResolvedAuthResource())+".json")
	for _, path := range []string{oldCredentials, oldCredentials + ".lock"} {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("removing old credentials %s: %w", path, err)
		}
	}

	return &loginMigration{
		configPath: configPath,
		proxyURL:   proxyCfg.URL,
		oldIssuer:  oldIssuer,
		newIssuer:  advertised.IssuerURL,
	}, nil
}

// signOutServer clears the running server's credentials when it still signs in
// with oldIssuer. The server owns those credentials and keeps using the config
// it loaded at startup until it restarts.
func signOutServer(ctx context.Context, oldIssuer string) {
	ctx, cancel := context.WithTimeout(ctx, authHintTimeout)
	defer cancel()

	var st serverapi.AuthStatusResponse
	if err := serverGetJSON(ctx, "/api/v1/auth/status", nil, &st); err != nil {
		return
	}

	if st.Enabled && strings.TrimRight(st.IssuerURL, "/") == oldIssuer {
		_ = serverPostJSON(ctx, "/api/v1/auth/logout", nil, nil)
	}
}

// rewriteProxyAuth sets mode, issuer_url and client_id of the primary proxy's
// auth block in the config and its config.user.yaml override, editing only
// those lines so the rest of each file stays as written. It then checks that
// the merged config signs in with the advertised issuer.
func rewriteProxyAuth(configPath string, advertised initAuthConfig) error {
	for _, path := range []string{configPath, config.UserConfigPath(configPath)} {
		if err := rewriteProxyAuthFile(path, advertised, path == configPath); err != nil {
			return err
		}
	}

	cfg, err := config.LoadWithUserOverrides(configPath)
	if err != nil {
		return err
	}

	if cfg.Proxy.ResolvedAuthIssuerURL() != strings.TrimRight(advertised.IssuerURL, "/") ||
		cfg.Proxy.Auth.ClientID != advertised.ClientID {
		return fmt.Errorf("proxy auth still resolves to %s after the update", cfg.Proxy.ResolvedAuthIssuerURL())
	}

	return nil
}

func rewriteProxyAuthFile(path string, advertised initAuthConfig, addMissing bool) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}

	auth := primaryProxyAuthNode(&doc)
	if auth == nil {
		return nil
	}

	if auth.Style&yaml.FlowStyle != 0 || len(auth.Content) == 0 {
		return fmt.Errorf("%s: proxy auth is not a block mapping", path)
	}

	fields := []struct{ key, value string }{
		{"mode", advertised.Mode},
		{"issuer_url", advertised.IssuerURL},
		{"client_id", advertised.ClientID},
	}

	lines := strings.Split(string(data), "\n")

	var missing []string

	for _, field := range fields {
		if field.value == "" {
			continue
		}

		key, value := mappingEntry(auth, field.key)
		if key == nil {
			if addMissing && (field.key != "mode" || field.value != "oauth") {
				missing = append(missing, fmt.Sprintf("%s: %s", field.key, strconv.Quote(field.value)))
			}

			continue
		}

		if value.Kind != yaml.ScalarNode || value.Line != key.Line {
			return fmt.Errorf("%s: proxy auth %s is not a single-line value", path, field.key)
		}

		line := lines[key.Line-1]
		rewritten := line[:key.Column-1] + key.Value + ": " + strconv.Quote(field.value)

		if value.LineComment != "" {
			rewritten += " " + value.LineComment
		}

		lines[key.Line-1] = rewritten
	}

	if len(missing) > 0 {
		first := auth.Content[0]
		indent := strings.Repeat(" ", first.Column-1)

		inserted := make([]string, 0, len(lines)+len(missing))
		inserted = append(inserted, lines[:first.Line-1]...)

		for _, entry := range missing {
			inserted = append(inserted, indent+entry)
		}

		lines = append(inserted, lines[first.Line-1:]...)
	}

	updated := strings.Join(lines, "\n")
	if updated == string(data) {
		return nil
	}

	info, err := os.Stat(path)
	if err != nil {
		return err
	}

	return os.WriteFile(path, []byte(updated), info.Mode().Perm())
}

// primaryProxyAuthNode returns the auth mapping of proxy, or of proxies[0],
// the proxy the server signs in to.
func primaryProxyAuthNode(doc *yaml.Node) *yaml.Node {
	if len(doc.Content) == 0 {
		return nil
	}

	root := doc.Content[0]

	var proxyNode *yaml.Node
	if _, single := mappingEntry(root, "proxy"); single != nil && single.Kind == yaml.MappingNode {
		proxyNode = single
	} else if _, list := mappingEntry(root, "proxies"); list != nil && list.Kind == yaml.SequenceNode && len(list.Content) > 0 {
		proxyNode = list.Content[0]
	}

	if proxyNode == nil {
		return nil
	}

	if _, auth := mappingEntry(proxyNode, "auth"); auth != nil && auth.Kind == yaml.MappingNode {
		return auth
	}

	return nil
}

func mappingEntry(node *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, nil
	}

	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i], node.Content[i+1]
		}
	}

	return nil, nil
}

func (m *loginMigration) printSummary() {
	fmt.Fprintf(os.Stderr, `
panda now signs in to %s through %s.
Your config (%s) still signed in through %s, which no longer gets data, so panda:
  - pointed the proxy login in your config at the new issuer and left the rest of it unchanged
  - removed your sign-in from the old issuer
`, m.proxyURL, m.newIssuer, m.configPath, m.oldIssuer)
}

func (m *loginMigration) signIn(ctx context.Context, serverRunning, startLogin bool) {
	switch {
	case !serverRunning:
		fmt.Fprintln(os.Stderr, "\nStart or restart your panda server ('panda server restart'), then run 'panda auth login' to sign in with GitHub.")
	case !startLogin:
	case !interactiveTerminal():
		fmt.Fprintln(os.Stderr, "\nRun 'panda auth login' in a terminal to sign in with GitHub. Commands that read data fail until you do.")
	default:
		fmt.Fprintln(os.Stderr, "\nSign in with GitHub to finish:")

		if err := authLogin(ctx, false); err != nil {
			fmt.Fprintf(os.Stderr, "\nSign-in did not finish (%v). Run 'panda auth login' to try again.\n", err)
		}
	}

	fmt.Fprintln(os.Stderr, "\nAccess follows your GitHub organisation membership. If you still get no data after signing in, ask the ethPandaOps team for access.")
}

func interactiveTerminal() bool {
	return os.Getenv("CI") == "" &&
		term.IsTerminal(int(os.Stdin.Fd())) &&
		term.IsTerminal(int(os.Stderr.Fd()))
}

// shouldCheckLogin reports whether a command run should check the proxy login
// first. 'panda server update' checks during the update itself.
func shouldCheckLogin(cmd *cobra.Command) bool {
	return !skipUpdateCheckCommands[cmd.Name()] &&
		!strings.HasPrefix(cmd.Name(), cobra.ShellCompRequestCmd) &&
		cmd != serverUpdateCmd
}

// checkLoginOnFirstRun runs the proxy login check once per panda version. It
// writes to stderr only, so a command's stdout stays parseable.
func checkLoginOnFirstRun(cmd *cobra.Command) {
	if data, err := os.ReadFile(loginCheckMarker()); err == nil && strings.TrimSpace(string(data)) == version.Version {
		return
	}

	ctx := commandContext(cmd)

	stdout := os.Stdout
	os.Stdout = os.Stderr

	defer func() { os.Stdout = stdout }()

	migration, err := migrateProxyLogin(ctx)
	if errors.Is(err, errProxyLoginUnknown) {
		log.WithError(err).Debug("Skipped proxy login check")

		return
	}

	recordLoginCheck()

	if err != nil {
		warnLoginMigrationFailed(err)

		return
	}

	if migration == nil {
		return
	}

	migration.printSummary()
	migration.signIn(ctx, restartRunningServer(ctx), cmd != authLoginCmd && cmd != loginCmd)
}

func warnLoginMigrationFailed(err error) {
	fmt.Fprintf(os.Stderr, "Warning: could not move your proxy login to the issuer the proxy uses now: %v\n"+
		"Run 'panda init --force' to regenerate your config, then 'panda auth login'.\n\n", err)
}

// restartRunningServer reports whether the server is running with the
// updated config.
func restartRunningServer(ctx context.Context) bool {
	if checkServerHealth(ctx) != nil {
		return false
	}

	compose := resolveComposeFile()
	if _, err := os.Stat(compose); err != nil {
		return false
	}

	fmt.Fprintln(os.Stderr, "\nRestarting the panda server with the new login settings...")

	if err := runComposeAndWait(ctx, compose, []string{"up", "-d", "--force-recreate"}, defaultServerHealthWaitTimeout); err != nil {
		fmt.Fprintf(os.Stderr, "Restarting the server failed: %v\n", err)

		return false
	}

	return true
}

func loginCheckMarker() string {
	return filepath.Join(configpath.DefaultConfigDir(), loginCheckFile)
}

func recordLoginCheck() {
	_ = os.WriteFile(loginCheckMarker(), []byte(version.Version), 0o600)
}
