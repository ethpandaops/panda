package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var ethnodeCmd = holder(&cobra.Command{
	GroupID: groupDirect,
	Use:     "ethnode",
	Short:   "Query Ethereum beacon and execution nodes",
})

func init() {
	rootCmd.AddCommand(ethnodeCmd)
	ethnodeCmd.AddCommand(ethNodeVersionCmd)

	ethNodeVersionCmd.ValidArgsFunction = completeEthNodeArgs
	alsoCalls(ethNodeVersionCmd, operations.EthNodeWeb3ClientVersion.Definition)
}

var ethNodeVersionCmd = recipe(&cobra.Command{
	Use:   "version <network> <instance>",
	Short: "Get node software version",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		node := operations.EthNodeArgs{Network: args[0], Instance: args[1]}

		beacon, err := call(commandContext(cmd), operations.EthNodeGetNodeVersion, node)
		if err != nil {
			return err
		}

		execution, execErr := call(commandContext(cmd), operations.EthNodeWeb3ClientVersion, node)

		if isJSON() {
			if execErr != nil {
				return printJSON(map[string]any{"beacon": beacon.value, "execution_error": execErr.Error()})
			}

			return printJSON(map[string]any{"beacon": beacon.value, "execution": execution.value})
		}

		fmt.Printf("CL: %s\n", printable(beacon.value.Data.Version))

		if execErr != nil {
			_, _ = fmt.Fprintf(os.Stderr, "EL: (error: %v)\n", execErr)

			return nil
		}

		fmt.Printf("EL: %s\n", printable(execution.value.Version))

		return nil
	},
}, operations.EthNodeGetNodeVersion.Definition)
