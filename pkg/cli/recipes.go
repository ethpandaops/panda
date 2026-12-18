package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/operations"
)

const (
	annotationRequires = "panda/requires"
	annotationCalls    = "panda/calls"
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
	ids := make([]string, 0, len(requires))

	for _, def := range requires {
		ids = append(ids, def.ID)
		recipeCommands[def.ID] = append(recipeCommands[def.ID], cmd)
	}

	annotate(cmd, annotationRequires, strings.Join(ids, ","))
	annotate(cmd, annotationWants, wantsFresh)

	run := cmd.RunE
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := requireOperations(cmd); err != nil {
			return err
		}

		return run(cmd, args)
	}

	return cmd
}

func alsoCalls(cmd *cobra.Command, defs ...operations.Definition) {
	ids := make([]string, 0, len(defs))

	for _, def := range defs {
		ids = append(ids, def.ID)
		recipeCommands[def.ID] = append(recipeCommands[def.ID], cmd)
	}

	annotate(cmd, annotationCalls, strings.Join(ids, ","))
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
	case grafted.catalog != nil:
		return grafted.entries, nil
	}

	c, err := loadCatalog(ctx, false, 0)
	if err != nil {
		return nil, err
	}

	graftCatalog(rootCmd, c)

	return grafted.entries, nil
}

func requireOperations(cmd *cobra.Command) error {
	return requireOperationIDs(cmd, strings.Split(cmd.Annotations[annotationRequires], ","))
}

func requireOperation(cmd *cobra.Command, def operations.Definition) error {
	return requireOperationIDs(cmd, []string{def.ID})
}

func requireOperationIDs(cmd *cobra.Command, ids []string) error {
	entries, err := catalogEntries(commandContext(cmd))
	if err != nil {
		return err
	}

	for _, id := range ids {
		if _, ok := entries[id]; id != "" && !ok {
			target, _ := loadServerTarget()

			return &operationMissingError{url: target.url, id: id, command: commandWords(cmd)}
		}
	}

	return nil
}

type catalogNeed int

const (
	needNone catalogNeed = iota
	needCached
	needFresh
)

func positionalWords(cmd *cobra.Command, args []string) []string {
	flags := cmd.Flags()

	var words []string

	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch {
		case arg == "--":
			return append(words, args[i+1:]...)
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
			words = append(words, arg)
		}
	}

	return words
}

func catalogNeedFor(args []string) (catalogNeed, *cobra.Command) {
	words := args
	completing, help := false, false

	if len(words) > 0 && (words[0] == cobra.ShellCompRequestCmd || words[0] == cobra.ShellCompNoDescRequestCmd) {
		completing = true
		words = words[1 : len(words)-min(len(words)-1, 1)]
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
	case cmd.Annotations[annotationWants] == wantsCached:
		return needCached, cmd
	case cmd.Annotations[annotationWants] == wantsFresh && lazy:
		return needCached, cmd
	case cmd.Annotations[annotationWants] == wantsFresh:
		return needFresh, cmd
	case cmd != rootCmd && !isHolder(cmd):
		return needNone, cmd
	case len(positionalWords(cmd, rest)) == 0:
		return needCached, cmd
	default:
		cmd = nil
	}

	if lazy {
		return needCached, cmd
	}

	return needFresh, cmd
}

func prepareCommands(ctx context.Context, args []string) error {
	ungraftCatalog()
	applyConfigFlag(args)

	need, target := catalogNeedFor(args)
	if need == needNone {
		return nil
	}

	c, err := loadCatalog(ctx, need == needCached, catalogFreshFor)
	if err == nil && need == needCached && target == nil {
		graftCatalog(rootCmd, c)

		if _, target = catalogNeedFor(args); target == nil {
			ungraftCatalog()

			c, err = loadCatalog(ctx, true, 0)
		}
	}

	if err != nil {
		grafted.err = err

		switch {
		case need == needFresh && target == nil:
			return err
		case slices.Contains([]string{cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd}, firstWord(args)):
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

func firstWord(args []string) string {
	if len(args) == 0 {
		return ""
	}

	return args[0]
}
