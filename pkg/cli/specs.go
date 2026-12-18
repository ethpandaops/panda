package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/types"
)

var (
	specsFork   string
	specsPrefix string
)

var specsCmd = &cobra.Command{
	GroupID: groupDiscovery,
	Use:     "specs",
	Short:   "Read consensus-spec constants and documents",
	Long: `Read the consensus specs: constants, presets and configuration variables
by fork, and the spec documents themselves.

Examples:
  panda specs constant SLOTS_PER_EPOCH
  panda specs constant MAX_BLOBS_PER_BLOCK --fork deneb
  panda specs constants --prefix MAX_ --fork electra
  panda specs get electra beacon-chain`,
}

var specsConstantCmd = adapt(&cobra.Command{
	Use:   "constant <name>",
	Short: "Show a constant's value, from the latest fork that sets it unless --fork is given",
	Args:  cobra.ExactArgs(1),
}, operations.SpecsGetConstant, func(args []string) (operations.SpecsGetConstantArgs, error) {
	return operations.SpecsGetConstantArgs{Name: args[0], Fork: specsFork}, nil
}, func(constant types.SpecConstant) error {
	fmt.Printf("%s = %s (%s)\n", constant.Name, constant.Value, constant.Fork)

	return nil
})

var specsConstantsCmd = adapt(&cobra.Command{
	Use:   "constants",
	Short: "List constants, presets and configuration variables",
	Args:  cobra.NoArgs,
}, operations.SpecsListConstants, func([]string) (operations.SpecsListConstantsArgs, error) {
	return operations.SpecsListConstantsArgs{Prefix: specsPrefix, Fork: specsFork}, nil
}, func(list operations.SpecConstants) error {
	if len(list.Constants) == 0 {
		fmt.Println("No constants found.")

		return nil
	}

	rows := make([][]string, 0, len(list.Constants))
	for _, c := range list.Constants {
		rows = append(rows, []string{c.Name, c.Value, c.Fork})
	}

	printTable([]string{"NAME", "VALUE", "FORK"}, rows)

	return nil
})

var specsGetCmd = adapt(&cobra.Command{
	Use:   "get <fork> <topic>",
	Short: "Print a spec document, such as electra beacon-chain",
	Args:  cobra.ExactArgs(2),
}, operations.SpecsGetSpec, func(args []string) (operations.SpecsGetSpecArgs, error) {
	return operations.SpecsGetSpecArgs{Fork: args[0], Topic: args[1]}, nil
}, func(spec types.ConsensusSpec) error {
	fmt.Println(spec.Content)

	return nil
})

func init() {
	rootCmd.AddCommand(specsCmd)
	specsCmd.AddCommand(specsConstantCmd, specsConstantsCmd, specsGetCmd)

	specsConstantCmd.Flags().StringVar(&specsFork, "fork", "", "Fork to read the constant from")
	specsConstantsCmd.Flags().StringVar(&specsFork, "fork", "", "Only constants of this fork")
	specsConstantsCmd.Flags().StringVar(&specsPrefix, "prefix", "", "Only constants whose name starts with this")
}
