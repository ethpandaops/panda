package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/internal/github"
	"github.com/ethpandaops/panda/internal/version"
	"github.com/ethpandaops/panda/pkg/catalog"
)

const (
	groupWorkflow  = "workflow"
	groupDiscovery = "discovery"
	groupDirect    = "direct"
	groupSetup     = "setup"
)

var (
	cfgFile  string
	logLevel string
	log      = logrus.New()
)

const rootLong = `Ethereum network analytics CLI.

For data questions, follow the discovery workflow instead of guessing commands,
tables, columns, or query syntax:

  1. Find available data: panda datasets, panda datasources, panda schema
  2. Search prior art: panda search examples "<topic>"
  3. Search procedures when the task is multi-step: panda search runbooks "<topic>"
  4. Search protocol constants/specs: panda search consensus-specs "<topic>"
  5. Read dataset rules when a search result names one: panda datasets <name>
  6. Run the narrowest command that fits

Most topic words are search terms, not subcommands. Full guide:

  panda getting-started

Most commands reach data through the ethPandaOps proxy and need a one-time
GitHub sign-in: panda auth login`

var updateResult = make(chan *string, 1)

var skipUpdateCheckCommands = map[string]bool{
	"upgrade":    true,
	"version":    true,
	"completion": true,
	"init":       true,
	"help":       true,
	"token":      true,
	"kubectl":    true,
	"ssh":        true,
	"cert":       true,
}

var rootCmd = &cobra.Command{
	Use:     "panda",
	Short:   "Ethereum network analytics CLI",
	Version: fmt.Sprintf("%s (commit: %s, built: %s)", version.Version, version.GitCommit, version.BuildTime),
	Long:    rootLong,
	PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
		level, err := logrus.ParseLevel(logLevel)
		if err != nil {
			return err
		}

		log.SetLevel(level)
		log.SetFormatter(&logrus.TextFormatter{
			FullTimestamp: true,
		})

		if jsonFlag, _ := cmd.Flags().GetBool("json"); jsonFlag {
			outputFormat = "json"
		}

		if shouldCheckForUpdate(cmd) {
			go backgroundUpdateCheck()
		}

		if shouldCheckLogin(cmd) {
			checkLoginOnFirstRun(cmd)
		}

		return nil
	},
	PersistentPostRunE: func(cmd *cobra.Command, _ []string) error {
		if !shouldCheckForUpdate(cmd) {
			return nil
		}

		printUpdateNotification()

		return nil
	},
	SilenceUsage:  true,
	SilenceErrors: true,
}

func Execute() {
	err := executeWithSignals()
	if err == nil {
		return
	}

	os.Exit(1)
}

func executeWithSignals() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	configureAccessCommandVisibility(os.Args[1:])

	if err := prepareCommands(ctx, os.Args[1:]); err != nil {
		printError(err)

		return err
	}

	bindPlaceholders(os.Args[1:])

	cmd, err := rootCmd.ExecuteContextC(ctx)
	if err == nil {
		return nil
	}

	printError(err)

	var unreachable *serverUnreachableError

	hint := unknownCommandHint(err)
	if hint == "" && ctx.Err() == nil && !errors.As(err, &unreachable) {
		hint = authRequiredHint(ctx, cmd)
	}

	if hint != "" {
		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr, hint)
	}

	return err
}

func printError(err error) {
	fmt.Fprintln(os.Stderr, "Error: "+catalog.Sanitize(err.Error()))
}

func noArgs(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}

	for _, arg := range args {
		if flag := strings.TrimLeft(arg, "\u2010\u2011\u2012\u2013\u2014\u2015\u2212"); flag != arg {
			return fmt.Errorf("unexpected argument %q: did you mean --%s? Type the flag with two hyphens; chat apps often turn \"--\" into a dash", arg, flag)
		}
	}

	return fmt.Errorf("'panda %s' takes no arguments, got %q", cmd.Name(), args[0])
}

func unknownCommandHint(err error) string {
	if err == nil || !strings.Contains(err.Error(), "unknown command") {
		return ""
	}

	tip := `Tip: panda has fixed workflow, discovery, and datasource commands; most topic words are search terms, not commands. Run 'panda getting-started' for the workflow.`

	if grafted.dropped > 0 {
		tip = fmt.Sprintf("panda could not read %d of the server's commands, which a newer panda may know; run 'panda upgrade'.\n", grafted.dropped) + tip
	}

	return tip
}

func init() {
	rootCmd.SetVersionTemplate("panda version {{.Version}}\n")

	rootCmd.AddGroup(
		&cobra.Group{ID: groupWorkflow, Title: "Workflow:"},
		&cobra.Group{ID: groupDiscovery, Title: "Discovery:"},
		&cobra.Group{ID: groupDirect, Title: "Direct Access:"},
		&cobra.Group{ID: groupSetup, Title: "Setup:"},
	)

	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "",
		"config file (default: $PANDA_CONFIG, ~/.config/panda/config.yaml, or ./config.yaml)")
	rootCmd.PersistentFlags().StringVar(&logLevel, "log-level", "info",
		"log level (debug, info, warn, error)")
	rootCmd.PersistentFlags().StringVarP(&outputFormat, "output", "o", "text",
		"output format (text, json)")
	rootCmd.PersistentFlags().Bool("json", false,
		"output in JSON format (shorthand for --output json)")
	_ = rootCmd.PersistentFlags().MarkHidden("json")

	_ = rootCmd.RegisterFlagCompletionFunc("log-level", cobra.FixedCompletions(
		[]string{"debug", "info", "warn", "error"}, cobra.ShellCompDirectiveNoFileComp,
	))
	_ = rootCmd.RegisterFlagCompletionFunc("output", cobra.FixedCompletions(
		[]string{"text", "json"}, cobra.ShellCompDirectiveNoFileComp,
	))
	_ = rootCmd.RegisterFlagCompletionFunc("config",
		func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
			return []string{"yaml", "yml"}, cobra.ShellCompDirectiveFilterFileExt
		})
}

func shouldCheckForUpdate(cmd *cobra.Command) bool {
	return version.Version != "dev" && !skipUpdateCheckCommands[cmd.Name()]
}

func backgroundUpdateCheck() {
	if cache, _ := github.LoadCache(); cache != nil && cache.IsFresh() {
		updateResult <- &cache.LatestVersion
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	checker := github.NewReleaseChecker(github.RepoOwner, github.RepoName)

	release, err := checker.LatestRelease(ctx)
	if err != nil {
		updateResult <- nil
		return
	}

	_ = github.SaveCache(&github.UpdateCache{
		LatestVersion: release.TagName,
		CheckedAt:     time.Now(),
	})

	updateResult <- &release.TagName
}

func printUpdateNotification() {
	var latestVersion *string

	select {
	case latestVersion = <-updateResult:
	case <-time.After(2 * time.Second):
		return
	}

	if latestVersion == nil {
		return
	}

	if version.IsNewer(version.Version, *latestVersion) {
		fmt.Fprintf(os.Stderr,
			"\nUpdate available: %s -> %s. Run 'panda upgrade' to update.\n",
			version.Version, *latestVersion,
		)
	}
}
