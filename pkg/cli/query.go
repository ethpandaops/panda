package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/operations"
)

var queryCmd = &cobra.Command{
	GroupID: groupWorkflow,
	Use:     "query <operation> ['<args as JSON>']",
	Short:   "Run a read operation by id, as the MCP query tool does",
	Long: `Run any read operation by its id with its arguments as a JSON object, the
same way an agent runs it with the MCP query tool. Operations that change
something run with 'panda trigger'.

Find operations and their arguments with 'panda search operations "<topic>"'
and 'panda search operations <id>'. JSON results print as JSON; any other
result, such as SSZ bytes or tab-separated rows, is written unchanged.

Examples:
  panda query dora.get_validator '{"network": "hoodi", "index_or_pubkey": "1"}'
  panda query block_archive.download_ssz '{"network": "hoodi", "slot": 2000000, "block_root": "0x..."}' > block.ssz`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runOperationByID(cmd, catalog.EffectRead, args)
	},
}

var triggerCmd = &cobra.Command{
	GroupID: groupWorkflow,
	Use:     "trigger <operation> ['<args as JSON>']",
	Short:   "Run an operation that changes something, as the MCP trigger tool does",
	Long: `Run an operation with side effects, such as starting a faucet claim or a
workflow, by its id with its arguments as a JSON object, the same way an agent
runs it with the MCP trigger tool. Read operations run with 'panda query'.

Examples:
  panda trigger evm.faucet_start '{"network": "hoodi", "address": "0x..."}'`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runOperationByID(cmd, catalog.EffectTrigger, args)
	},
}

func init() {
	rootCmd.AddCommand(recipe(queryCmd), recipe(triggerCmd))

	queryCmd.ValidArgsFunction = completeOperationIDs(catalog.EffectRead)
	triggerCmd.ValidArgsFunction = completeOperationIDs(catalog.EffectTrigger)
}

func runOperationByID(cmd *cobra.Command, effect string, args []string) error {
	id := args[0]

	entries, err := catalogEntries(commandContext(cmd))
	if err != nil {
		return err
	}

	entry, ok := entries[id]

	switch {
	case !ok:
		return fmt.Errorf("unknown operation %q; find operations with panda search operations \"<topic>\"", id)
	case entry.Effect == catalog.EffectTrigger && effect == catalog.EffectRead:
		return fmt.Errorf("%s changes something; run it with panda trigger %s", id, id)
	case entry.Effect == catalog.EffectRead && effect == catalog.EffectTrigger:
		return fmt.Errorf("%s changes nothing; run it with panda query %s", id, id)
	}

	opArgs := map[string]any{}

	if len(args) == 2 {
		value, err := decodeJSONValue(args[1])

		object, isObject := value.(map[string]any)
		if err != nil || !isObject {
			return fmt.Errorf("the arguments must be a JSON object, such as '{\"network\": \"hoodi\"}'")
		}

		opArgs = object
	}

	if err := catalog.ValidateArgs(entry.Args, opArgs); err != nil {
		return err
	}

	answer, err := runOperation(commandContext(cmd), id, opArgs)
	if err != nil {
		return err
	}

	return catalog.Render{Kind: catalog.RenderJSON}.Print(answer, stdoutOutput(nil))
}

func completeOperationIDs(effect string) cobra.CompletionFunc {
	return func(_ *cobra.Command, args []string, prefix string) ([]string, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		var ids []string

		for id, entry := range grafted.entries {
			if entry.Effect == effect && strings.HasPrefix(id, prefix) {
				ids = append(ids, id+"\t"+catalog.Sanitize(entry.Summary))
			}
		}

		slices.Sort(ids)

		return ids, cobra.ShellCompDirectiveNoFileComp
	}
}

func operationUsage(id, tool string, args []operations.Arg) string {
	for _, cmds := range [][]*cobra.Command{grafted.byOp[id], recipeCommands[id]} {
		if len(cmds) > 0 {
			return commandUsage(cmds[0])
		}
	}

	if args == nil {
		return fmt.Sprintf("panda %s %s '<args as JSON>'", tool, id)
	}

	example := map[string]any{}
	for _, arg := range args {
		if arg.Required {
			example[arg.Name] = "<" + arg.Name + ">"
		}
	}

	var encoded bytes.Buffer

	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(example)

	return fmt.Sprintf("panda %s %s '%s'", tool, id, strings.TrimSpace(encoded.String()))
}

func commandUsage(cmd *cobra.Command) string {
	var words []string

	for c := cmd.Parent(); c != nil; c = c.Parent() {
		name := c.Name()
		if arg := c.Annotations[annotationPlaceholder]; arg != "" {
			name = "<" + arg + ">"
		}

		words = append([]string{name}, words...)
	}

	return strings.Join(words, " ") + " " + cmd.Use
}
