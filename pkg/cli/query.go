package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime"
	"os"
	"strings"

	"github.com/spf13/cobra"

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
		return runOperationByID(cmd, operations.Read, args)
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

	response, err := serverOperationRaw(commandContext(cmd), id, opArgs)
	if err != nil {
		return err
	}

	if mediaType, _, _ := mime.ParseMediaType(response.ContentType); mediaType == "application/json" {
		return printJSONBytes(response.Body)
	}

	_, err = os.Stdout.Write(response.Body)

	return err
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

func operationUsage(op operations.Definition, args []operations.Arg) string {
	if cmds := operationCommands[op.ID]; len(cmds) > 0 && cmds[0].Runnable() {
		return commandUsage(cmds[0])
	}

	tool := "query"
	if op.Effect == operations.Trigger {
		tool = "trigger"
	}

	if args == nil {
		return fmt.Sprintf("panda %s %s '<args as JSON>'", tool, op.ID)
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

	return fmt.Sprintf("panda %s %s '%s'", tool, op.ID, strings.TrimSpace(encoded.String()))
}

func commandUsage(cmd *cobra.Command) string {
	path := cmd.Parent().CommandPath()
	if network := cmd.Parent(); network.Annotations[devnetNetworkLevel] != "" {
		path = network.Parent().CommandPath() + " <network>"
	}

	return path + " " + cmd.Use
}
