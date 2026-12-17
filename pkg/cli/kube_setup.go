package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/configpath"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

const servedAccessTimeout = 15 * time.Second

var (
	kubeSetupClusters      []string
	kubeSetupKubeconfig    string
	kubeSetupNoBrowser     bool
	kubeSetupAcceptChanges bool
)

var kubeSetupCmd = &cobra.Command{
	Use:     "setup",
	Aliases: []string{"login"},
	Short:   "Add your Kubernetes clusters to your kubeconfig",
	Long: `Add a context, cluster and user for each Kubernetes cluster in the access
list to your kubeconfig. Run it after 'panda auth login', and again when the
list changes.

The proxy serves the access list through the panda server once the server is
signed in ('panda auth login'). The access section of your config, usually in
config.user.yaml, overrides and extends it, and is used alone when the server
can't be reached.

People sign in once per issuer with the device flow, which 'panda auth login'
has usually done already; panda opens the browser unless --no-browser is set.
With a subject token command ($` + subjectTokenCommandEnv + `, or an entry's
subject_token_command) panda exchanges that command's tokens at the entry's
subject token client instead, and signs nobody in. It runs the command only
for entries that your access config names, and skips the rest.

panda then gets a token for each cluster, so a cluster that refuses you shows
up now, and caches it for 'panda kube token'. It writes the kubeconfig named by
--kubeconfig, the first path in $KUBECONFIG, or ~/.kube/config. It only changes
entries whose user runs 'panda kube token', writes nothing when another entry
has the same name, and never changes current-context.

panda prints every destination of the entries it uses: issuers, API servers,
SSH CAs and jump hosts. It pins each cluster's issuer, client and server the
first time it sees the cluster, and refuses a served list that changes them
until you run it with --accept-changes. Clusters in your own access config are
pinned as they are.

Exits 1 when a cluster refused a token; its entries are still written.`,
	Args: noArgs,
	RunE: runKubeSetup,
}

func init() {
	kubeCmd.AddCommand(kubeSetupCmd)

	kubeSetupCmd.Flags().StringArrayVar(&kubeSetupClusters, "cluster", nil, "only add this cluster (repeatable)")
	kubeSetupCmd.Flags().StringVar(&kubeSetupKubeconfig, "kubeconfig", "", "kubeconfig to write (default: first path in $KUBECONFIG, or ~/.kube/config)")
	kubeSetupCmd.Flags().BoolVar(&kubeSetupNoBrowser, "no-browser", false, "print the sign-in URL without opening a browser")
	kubeSetupCmd.Flags().BoolVar(&kubeSetupAcceptChanges, acceptChangesFlag, false, "accept served destinations that differ from the ones panda pinned")
}

type kubeSetupGroup struct {
	session *session
	entry   access.Entry
}

func runKubeSetup(cmd *cobra.Command, _ []string) error {
	ctx := commandContext(cmd)
	stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()

	entries, local, err := loadAccessList(ctx, stderr)
	if err != nil {
		return err
	}

	if countClusters(entries) == 0 {
		return errors.New("no Kubernetes clusters to add: sign in with 'panda auth login' so the proxy can list them, " +
			"or add them to the access section of config.user.yaml")
	}

	if entries, err = selectClusters(entries, kubeSetupClusters); err != nil {
		return err
	}

	path, err := kubeconfigPath(kubeSetupKubeconfig)
	if err != nil {
		return err
	}

	groups, kubeEntries := planKubeSetup(entries, os.Getenv(subjectTokenCommandEnv), pandaCommand(), stderr)
	if len(kubeEntries) == 0 {
		return fmt.Errorf("no Kubernetes clusters to add: with $%s set, add the issuer and client to the access section of config.user.yaml",
			subjectTokenCommandEnv)
	}

	planned := make([]access.Entry, 0, len(groups))
	for _, group := range groups {
		planned = append(planned, group.entry)
	}

	printDestinations(stdout, planned)

	k, err := readKubeconfig(path)
	if err != nil {
		return err
	}

	if err := k.checkOwnership(kubeEntries); err != nil {
		return err
	}

	if err := pinClusters(planned, localDestinationsOf(local), kubeSetupAcceptChanges, "panda kube setup --"+acceptChangesFlag); err != nil {
		return err
	}

	refused := getClusterTokens(ctx, groups)

	changed, err := writeKubeconfig(path, kubeEntries)
	if err != nil {
		return err
	}

	names := make([]string, 0, len(kubeEntries))
	for _, entry := range kubeEntries {
		names = append(names, entry.Name)
	}

	if changed {
		_, _ = fmt.Fprintf(stdout, "Added %d Kubernetes contexts to %s: %s\n", len(names), path, strings.Join(names, ", "))
	} else {
		_, _ = fmt.Fprintf(stdout, "%s already has these %d Kubernetes contexts: %s\n", path, len(names), strings.Join(names, ", "))
	}

	if len(refused) > 0 {
		for _, name := range names {
			if err, ok := refused[name]; ok {
				_, _ = fmt.Fprintf(stderr, "%s: no token: %v\n", name, err)
			}
		}

		return fmt.Errorf("%d of %d clusters gave no token", len(refused), len(names))
	}

	_, _ = fmt.Fprintf(stdout, "Try: kubectl --context %s auth whoami\n", names[0])

	return nil
}

// planKubeSetup makes a session per entry and the kubeconfig entries for its
// clusters. A subject token command from the environment overrides the
// entry's; only the entry's own command goes into the kubeconfig. With a
// command in the environment, entries that local config doesn't name are
// skipped.
func planKubeSetup(entries []access.Entry, envCommand, command string, prompt io.Writer) ([]kubeSetupGroup, []kubeconfigEntry) {
	var (
		groups      []kubeSetupGroup
		kubeEntries []kubeconfigEntry
	)

	for _, entry := range entries {
		if len(entry.Kubernetes) == 0 {
			continue
		}

		if envCommand != "" && !entry.Local {
			_, _ = fmt.Fprintf(prompt, "Skipping %s: $%s only runs for issuers in your access config, and %s with client %s isn't there\n",
				strings.Join(clusterNames(entry.Kubernetes), ", "), subjectTokenCommandEnv, entry.IssuerURL, entry.ClientID)

			continue
		}

		s := entrySession(entry, envCommand, prompt, !kubeSetupNoBrowser)

		for _, cluster := range entry.Kubernetes {
			args := []string{"kube", "token", "--cluster", cluster.Name, "--issuer", s.issuer, "--client-id", s.clientID, "--audience", cluster.Audience}
			for _, scope := range s.scopes {
				args = append(args, "--scope", scope)
			}

			if envCommand == "" && entry.SubjectTokenCommand != "" {
				args = append(args, "--subject-token-command", entry.SubjectTokenCommand)
			}

			kubeEntries = append(kubeEntries, kubeconfigEntry{
				Name:                     cluster.Name,
				Server:                   cluster.Server,
				CertificateAuthorityData: cluster.CertificateAuthorityData,
				Command:                  command,
				Args:                     args,
			})
		}

		groups = append(groups, kubeSetupGroup{session: s, entry: entry})
	}

	return groups, kubeEntries
}

func entrySession(entry access.Entry, envCommand string, prompt io.Writer, openBrowser bool) *session {
	subjectCommand := envCommand
	if subjectCommand == "" {
		subjectCommand = entry.SubjectTokenCommand
	}

	issuer, clientID := entry.ExchangeClient(subjectCommand != "")

	return &session{
		issuer:         issuer,
		clientID:       clientID,
		scopes:         entry.EffectiveScopes(),
		subjectCommand: subjectCommand,
		prompt:         prompt,
		openBrowser:    openBrowser,
	}
}

func getClusterTokens(ctx context.Context, groups []kubeSetupGroup) map[string]error {
	refused := make(map[string]error)

	for _, group := range groups {
		s := group.session

		if s.subjectCommand == "" {
			if _, _, err := s.SubjectToken(ctx); err != nil {
				for _, cluster := range group.entry.Kubernetes {
					refused[cluster.Name] = fmt.Errorf("signing in at %s: %w", s.issuer, err)
				}

				continue
			}
		}

		for _, cluster := range group.entry.Kubernetes {
			tokens, err := s.Exchange(ctx, cluster.Audience)
			if err != nil {
				refused[cluster.Name] = err

				continue
			}

			cachePath, err := kubeTokenCachePath(s, cluster.Audience)
			if err == nil {
				err = saveKubeToken(cachePath, tokens)
			}

			if err != nil {
				log.WithError(err).Warn("Could not cache the cluster token")
			}
		}
	}

	return refused
}

func loadAccessList(ctx context.Context, warn io.Writer) (merged, local []access.Entry, err error) {
	local, err = localAccess()
	if err != nil {
		return nil, nil, err
	}

	if err := access.Validate(local); err != nil {
		return nil, nil, fmt.Errorf("access config: %w", err)
	}

	served, err := servedAccess(ctx)
	var apiErr *apiError
	switch {
	case errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound:
		_, _ = fmt.Fprintln(warn, "The panda server doesn't serve an access list; run 'panda server update' for one that does. Using your own access config.")
	case err != nil:
		_, _ = fmt.Fprintf(warn, "Could not get the access list from the panda server: %v\n", err)
	default:
		if err := access.Validate(served); err != nil {
			_, _ = fmt.Fprintf(warn, "Ignoring the access list from the panda server, which is not valid: %v\n", err)
			served = nil
		}
	}

	merged = access.Merge(served, local)
	if err := access.Validate(merged); err != nil {
		return nil, nil, fmt.Errorf("access list: %w", err)
	}

	return merged, local, nil
}

func localAccess() ([]access.Entry, error) {
	return localAccessAt(cfgFile)
}

func localAccessAt(configPath string) ([]access.Entry, error) {
	path, err := configpath.ResolveAppConfigPath(configPath)
	if err != nil {
		var notFound *configpath.NotFoundError
		if errors.As(err, &notFound) {
			return nil, nil
		}

		return nil, err
	}

	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	cfg, err := config.LoadWithUserOverrides(path)
	if err != nil {
		return nil, err
	}

	if len(cfg.Access) > 0 && configpath.FromWorkingDirectory(configPath) {
		return nil, fmt.Errorf("panda refuses the access section of %s, which is relative to the working directory: "+
			"name the config with --config or $PANDA_CONFIG, or keep it in ~/.config/panda with HOME set", path)
	}

	return cfg.Access, nil
}

func servedAccess(ctx context.Context) ([]access.Entry, error) {
	ctx, cancel := context.WithTimeout(ctx, servedAccessTimeout)
	defer cancel()

	var resp serverapi.InfrastructureResponse
	if err := serverGetJSON(ctx, "/api/v1/infrastructure", nil, &resp); err != nil {
		return nil, err
	}

	return resp.Access, nil
}

func clusterNames(clusters []access.Cluster) []string {
	names := make([]string, 0, len(clusters))
	for _, cluster := range clusters {
		names = append(names, cluster.Name)
	}

	return names
}

func countClusters(entries []access.Entry) int {
	n := 0
	for _, entry := range entries {
		n += len(entry.Kubernetes)
	}

	return n
}

func selectClusters(entries []access.Entry, names []string) ([]access.Entry, error) {
	if len(names) == 0 {
		return entries, nil
	}

	var (
		selected []access.Entry
		known    []string
		found    = make(map[string]bool, len(names))
	)

	for _, entry := range entries {
		var clusters []access.Cluster

		for _, cluster := range entry.Kubernetes {
			known = append(known, cluster.Name)

			if slices.Contains(names, cluster.Name) {
				clusters = append(clusters, cluster)
				found[cluster.Name] = true
			}
		}

		if len(clusters) > 0 {
			entry.Kubernetes = clusters
			selected = append(selected, entry)
		}
	}

	for _, name := range names {
		if !found[name] {
			return nil, fmt.Errorf("no cluster named %q in the access list; it has %s", name, strings.Join(known, ", "))
		}
	}

	return selected, nil
}

// pandaCommand is the command kubectl runs for 'panda kube token': "panda"
// when that is this binary on PATH, and this binary's path otherwise.
func pandaCommand() string {
	self, err := os.Executable()
	if err != nil {
		return "panda"
	}

	if onPath, err := exec.LookPath("panda"); err == nil {
		selfInfo, selfErr := os.Stat(self)
		pathInfo, pathErr := os.Stat(onPath)

		if selfErr == nil && pathErr == nil && os.SameFile(selfInfo, pathInfo) {
			return "panda"
		}
	}

	return self
}
