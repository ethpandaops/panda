package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

type serviceNetworksOperation = operations.Operation[struct{}, operations.ServiceNetworks]

func serviceNetworksCmd(short string, op *serviceNetworksOperation, empty string) *cobra.Command {
	return adapt(&cobra.Command{
		Use:   "networks",
		Short: short,
		Args:  cobra.NoArgs,
	}, op, func([]string) (struct{}, error) { return struct{}{}, nil }, func(list operations.ServiceNetworks) error {
		if len(list.Networks) == 0 {
			fmt.Println(empty)

			return nil
		}

		rows := make([][]string, 0, len(list.Networks))
		for _, network := range list.Networks {
			rows = append(rows, []string{network.Name, network.URL})
		}

		printTable([]string{"NAME", "URL"}, rows)

		return nil
	})
}

func completeServiceNetworkNames(op *serviceNetworksOperation) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		res, err := call(commandContext(cmd), op, struct{}{})
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		names := make([]string, 0, len(res.value.Networks))
		for _, network := range res.value.Networks {
			names = append(names, network.Name)
		}

		return names, cobra.ShellCompDirectiveNoFileComp
	}
}

func printLink(link operations.Link) error {
	fmt.Println(link.URL)

	return nil
}

func printValueJSON[R any](value R) error {
	return printJSON(value)
}
