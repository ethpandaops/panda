package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/pkg/operations"
)

var queryCmd = &cobra.Command{
	GroupID: groupWorkflow,
	Use:     "query <operation> ['<args as JSON>']",
	Short:   "Run any read operation by id, with its arguments as JSON",
	Long: `Run any read operation by its id with its arguments as a JSON object, the
same way an agent runs it with the MCP query tool. Operations that change
something run with 'panda trigger'.

Find operations and their arguments with 'panda search operations "<topic>"'
and 'panda search operations <id>'. Results print as they do for the
operation's own command: -o json for the whole answer.

Examples:
  panda query dora.get_validator '{"network": "hoodi", "index_or_pubkey": "1"}'
  panda query block_archive.download_ssz '{"network": "hoodi", "slot": 2000000, "block_root": "0x..."}' > block.ssz`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runOperationByID(cmd, operations.Read, args)
	},
}

var triggerCmd = &cobra.Command{
	GroupID: groupWorkflow,
	Use:     "trigger <operation> ['<args as JSON>']",
	Short:   "Run any operation that changes something by id, with its arguments as JSON",
	Long: `Run an operation with side effects, such as starting a faucet claim or a
workflow, by its id with its arguments as a JSON object, the same way an agent
runs it with the MCP trigger tool. Read operations run with 'panda query'.

Examples:
  panda trigger evm.faucet_start '{"network": "hoodi", "address": "0x..."}'`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runOperationByID(cmd, operations.Trigger, args)
	},
}

func init() {
	rootCmd.AddCommand(queryCmd, triggerCmd)

	queryCmd.ValidArgsFunction = completeOperationIDs(operations.Read)
	triggerCmd.ValidArgsFunction = completeOperationIDs(operations.Trigger)
}

func runOperationByID(cmd *cobra.Command, effect operations.Effect, args []string) error {
	id := args[0]

	def, ok := knownOperation(id)
	switch {
	case !ok:
		return fmt.Errorf("unknown operation %q; find operations with panda search operations \"<topic>\"", id)
	case def.Effect == operations.Trigger && effect == operations.Read:
		return fmt.Errorf("%s changes something; run it with panda trigger %s", id, id)
	case def.Effect == operations.Read && effect == operations.Trigger:
		return fmt.Errorf("%s changes nothing; run it with panda query %s", id, id)
	}

	opArgs := map[string]any{}

	if len(args) == 2 {
		decoder := json.NewDecoder(strings.NewReader(args[1]))
		decoder.UseNumber()

		if err := decoder.Decode(&opArgs); err != nil {
			return fmt.Errorf("the arguments must be a JSON object, such as '{\"network\": \"hoodi\"}': %w", err)
		}
	}

	return runOperation(commandContext(cmd), id, opArgs, nil)
}

func knownOperation(id string) (operations.Definition, bool) {
	for _, def := range knownOperations() {
		if def.ID == id {
			return def, true
		}
	}

	return operations.Definition{}, false
}

func completeOperationIDs(effect operations.Effect) cobra.CompletionFunc {
	return func(_ *cobra.Command, args []string, prefix string) ([]string, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		var ids []string

		for _, def := range knownOperations() {
			if def.Effect == effect && strings.HasPrefix(def.ID, prefix) {
				ids = append(ids, def.ID+"\t"+def.Summary)
			}
		}

		return ids, cobra.ShellCompDirectiveNoFileComp
	}
}

// operationUsage is the command line that runs the operation id, by its own
// command when it has one.
func operationUsage(id string) string {
	if id == operations.UploadsCreate.ID {
		return uploadCmd.UseLine()
	}

	def, _ := knownOperation(id)
	prefix, name, _ := strings.Cut(id, ".")

	if group := operationGroupCmds[prefix]; group != nil {
		for _, cmd := range group.Commands() {
			if cmd.Name() == kebab(name) {
				return group.CommandPath() + " " + cmd.Use
			}
		}
	}

	for _, svc := range devnet.Services {
		for _, op := range svc.Operations {
			if op.ID == id {
				return op.Usage(svc.Name)
			}
		}
	}

	tool := "query"
	if def.Effect == operations.Trigger {
		tool = "trigger"
	}

	return fmt.Sprintf("panda %s %s '<args as JSON>'", tool, id)
}
