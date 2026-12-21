package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/configpath"
	"github.com/ethpandaops/panda/pkg/operations"
)

const (
	annotationRequires = "panda/requires/"
	annotationWants    = "panda/wants-catalog"

	wantsFresh  = "fresh"
	wantsCached = "cached"
)

var recipeCommands = map[string][]*cobra.Command{}

func annotate(cmd *cobra.Command, key, value string) {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}

	cmd.Annotations[key] = value
}

func recipe(cmd *cobra.Command, requires ...operations.Definition) *cobra.Command {
	alsoCalls(cmd, requires...)

	for _, def := range requires {
		annotate(cmd, annotationRequires+def.ID, "true")
	}

	annotate(cmd, annotationWants, wantsFresh)

	run := cmd.RunE
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := requireOperations(cmd, requires...); err != nil {
			return err
		}

		return run(cmd, args)
	}

	return cmd
}

func alsoCalls(cmd *cobra.Command, defs ...operations.Definition) {
	for _, def := range defs {
		recipeCommands[def.ID] = append(recipeCommands[def.ID], cmd)
	}
}

type operationMissingError struct {
	url, id, command string
}

func (e *operationMissingError) Error() string {
	return fmt.Sprintf("the panda server at %s does not offer %s, which '%s' runs; upgrade the server, "+
		"or, on hosted panda, allow it for this connection on your connections page", e.url, e.id, e.command)
}

func catalogEntries(ctx context.Context) (map[string]catalog.Entry, error) {
	switch {
	case grafted.err != nil:
		return nil, grafted.err
	case grafted.entries != nil:
		return grafted.entries, nil
	}

	c, err := loadCatalog(ctx, false, 0)
	if err != nil {
		return nil, err
	}

	graftCatalog(rootCmd, c)

	return grafted.entries, nil
}

func requireOperations(cmd *cobra.Command, defs ...operations.Definition) error {
	entries, err := catalogEntries(commandContext(cmd))
	if err != nil {
		return err
	}

	for _, def := range defs {
		if _, ok := entries[def.ID]; !ok {
			target, _ := loadServerTarget()

			return &operationMissingError{url: target.url, id: def.ID, command: commandWords(cmd)}
		}
	}

	return nil
}

type catalogNeed int

const (
	needNone catalogNeed = iota
	needBrowse
	needCached
	needFresh
)

func hasPositional(cmd *cobra.Command, args []string) bool {
	flags := cmd.Flags()

	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch {
		case arg == "--":
			return i+1 < len(args)
		case strings.HasPrefix(arg, "--"):
			name, _, hasValue := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
			if f := flags.Lookup(name); !hasValue && f != nil && f.NoOptDefVal == "" {
				i++
			}
		case strings.HasPrefix(arg, "-") && len(arg) > 1:
			if f := flags.ShorthandLookup(arg[1:2]); len(arg) == 2 && f != nil && f.NoOptDefVal == "" {
				i++
			}
		default:
			return true
		}
	}

	return false
}

func isCompletion(args []string) bool {
	return len(args) > 0 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd)
}

func catalogNeedFor(args []string) (catalogNeed, *cobra.Command) {
	words := args
	completing, help := isCompletion(args), false

	if completing {
		words = words[1:max(1, len(words)-1)]
	}

	if len(words) > 0 && words[0] == "help" {
		help = true
		words = words[1:]
	}

	for _, w := range words {
		switch w {
		case "-h", "--help":
			help = true
		case "--version":
			if !completing {
				return needNone, rootCmd
			}
		}
	}

	if !completing && len(words) > 0 && words[0] == "completion" {
		return needNone, rootCmd
	}

	lazy := completing || help

	cmd, rest, err := rootCmd.Find(words)

	switch {
	case err != nil:
		cmd = nil
	case cmd.Annotations[annotationWants] != "" && lazy:
		return needBrowse, cmd
	case cmd.Annotations[annotationWants] == wantsCached:
		return needCached, cmd
	case cmd.Annotations[annotationWants] == wantsFresh:
		return needFresh, cmd
	case cmd != rootCmd && !isHolder(cmd):
		return needNone, cmd
	case !hasPositional(cmd, rest):
		return needBrowse, cmd
	default:
		cmd = nil
	}

	if lazy {
		return needBrowse, cmd
	}

	return needFresh, cmd
}

func prepareCommands(ctx context.Context, args []string) error {
	ungraftCatalog()
	applyConfigFlag(args)

	need, target := catalogNeedFor(args)

	switch {
	case need == needNone:
		return nil
	case need == needBrowse && configpath.FromWorkingDirectory(cfgFile):
		if !isCompletion(args) {
			fmt.Fprintln(os.Stderr, "panda lists only its built-in commands, because it read its config from this directory; pass --config to list the server's commands too")
		}

		return nil
	}

	c, err := loadCatalog(ctx, need != needFresh, catalogFreshFor)
	if err == nil && need != needFresh && target == nil {
		graftCatalog(rootCmd, c)

		if _, target = catalogNeedFor(args); target != nil {
			return nil
		}

		ungraftCatalog()
		c, err = loadCatalog(ctx, true, 0)
	}

	if err != nil {
		grafted.err = err

		switch {
		case need == needFresh && target == nil:
			return err
		case isCompletion(args):
		case target == nil || target.Annotations[annotationWants] == "":
			fmt.Fprintf(os.Stderr, "panda could not read the server's commands, so only its built-in commands are listed: %s\n\n", catalog.Sanitize(err.Error()))
		}

		return nil
	}

	graftCatalog(rootCmd, c)

	return nil
}

func applyConfigFlag(args []string) {
	flags := pflag.NewFlagSet("panda", pflag.ContinueOnError)
	flags.ParseErrorsAllowlist.UnknownFlags = true
	flags.SetOutput(io.Discard)
	flags.StringVar(&cfgFile, "config", cfgFile, "")

	_ = flags.Parse(args)
}
