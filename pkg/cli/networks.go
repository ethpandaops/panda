package cli

import (
	"fmt"
	"sort"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var networksDevnetsOnly bool

var networksCmd = networkListCommand(&cobra.Command{
	GroupID: groupDiscovery,
	Use:     "networks",
	Aliases: []string{"network"},
	Short:   "List active networks from Cartographoor",
	Long: `List active Ethereum networks from the authoritative Cartographoor-backed
network inventory.

Examples:
  panda networks
  panda networks --devnets
  panda devnets
  panda devnet list
  panda networks -o json
  panda networks info fusaka-devnet-3
  panda networks forks fusaka-devnet-3
  panda networks clients fusaka-devnet-3
  panda networks endpoints fusaka-devnet-3`,
	Args: cobra.NoArgs,
}, &networksDevnetsOnly)

var networksListCmd = networkListCommand(&cobra.Command{
	Use:   "list",
	Short: "List active networks",
	Args:  cobra.NoArgs,
}, &networksDevnetsOnly)

var devnetsCmd = networkListCommand(&cobra.Command{
	GroupID: groupDiscovery,
	Use:     "devnets",
	Aliases: []string{"devnet"},
	Short:   "List active devnets from Cartographoor",
	Long: `List active devnet network ids from the authoritative Cartographoor-backed
network inventory.

Examples:
  panda devnets
  panda devnet list
  panda networks --devnets
  panda devnets -o json
  panda devnets info fusaka-devnet-3
  panda devnets endpoints fusaka-devnet-3
  panda devnets group fusaka
  panda devnets services
  panda devnets request glamsterdam-devnet-8 spamoor GET /api/spammers
  panda devnets token glamsterdam-devnet-8`,
	Args: cobra.NoArgs,
}, new(true))

var devnetsListCmd = networkListCommand(&cobra.Command{
	Use:   "list",
	Short: "List active devnets",
	Args:  cobra.NoArgs,
}, new(true))

var devnetsGroupCmd = adapt(&cobra.Command{
	Use:   "group <group>",
	Short: "List the devnets in a devnet group",
	Args:  cobra.ExactArgs(1),
}, operations.NetworkGroup, func(args []string) (operations.NetworkGroupArgs, error) {
	return operations.NetworkGroupArgs{Group: args[0]}, nil
}, func(group operations.DevnetGroup) error {
	return printNetworks(group.Networks, "No devnets in group "+group.Group+".")
})

func init() {
	rootCmd.AddCommand(networksCmd)
	rootCmd.AddCommand(devnetsCmd)

	networksCmd.Flags().BoolVar(&networksDevnetsOnly, "devnets", false, "Only show active devnet networks")
	networksCmd.AddCommand(networksListCmd)
	devnetsCmd.AddCommand(devnetsListCmd, devnetsGroupCmd)

	addNetworkDetailCommands(networksCmd)
	addNetworkDetailCommands(devnetsCmd)
}

func networkListCommand(cmd *cobra.Command, devnetsOnly *bool) *cobra.Command {
	return adapt(cmd, operations.NetworkList, func([]string) (operations.NetworkListArgs, error) {
		return operations.NetworkListArgs{DevnetsOnly: *devnetsOnly}, nil
	}, func(list operations.Networks) error {
		empty := "No active networks found."
		if *devnetsOnly {
			empty = "No active devnets found."
		}

		return printNetworks(list.Networks, empty)
	})
}

func addNetworkDetailCommands(parent *cobra.Command) {
	specs := []struct {
		use    string
		short  string
		render func(operations.Network) error
	}{
		{"info <network>", "Show full details for a network or devnet", printNetworkInfo},
		{"forks <network>", "Show the fork schedule for a network or devnet", printNetworkForks},
		{"clients <network>", "Show client images and versions for a network or devnet", printNetworkClients},
		{"endpoints <network>", "Show service endpoints (rpc, beacon, dora, ...) for a network or devnet", printNetworkEndpoints},
	}

	for _, spec := range specs {
		parent.AddCommand(adapt(&cobra.Command{
			Use:               spec.use,
			Short:             spec.short,
			Args:              cobra.ExactArgs(1),
			ValidArgsFunction: completeNetworkNames,
		}, operations.NetworkGet, func(args []string) (operations.NetworkGetArgs, error) {
			return operations.NetworkGetArgs{Network: args[0]}, nil
		}, spec.render))
	}
}

func printNetworkInfo(network operations.Network) error {
	pairs := [][2]string{{"ID", network.ID}}
	for _, kv := range [][2]string{
		{"Name", network.Name},
		{"Status", network.Status},
		{"Chain ID", nonZero(network.ChainID)},
		{"Devnet group", network.DevnetGroup},
		{"Genesis time", nonZero(network.GenesisTime)},
		{"Description", network.Description},
		{"Node inventory", network.NodeInventoryURL},
		{"Hive", network.HiveURL},
	} {
		if kv[1] != "" {
			pairs = append(pairs, kv)
		}
	}

	printKeyValue(pairs)

	if rows := forkRows(network.Forks); len(rows) > 0 {
		fmt.Println("\nForks:")
		printTable([]string{"LAYER", "FORK", "ACTIVATION"}, rows)
	}

	if rows := imageRows(network.Clients); len(rows) > 0 {
		fmt.Println("\nClients:")
		printTable([]string{"CLIENT", "VERSION"}, rows)
	}

	if rows := endpointRows(network.Endpoints); len(rows) > 0 {
		fmt.Println("\nEndpoints:")
		printTable([]string{"SERVICE", "URL"}, rows)
	}

	return nil
}

func printNetworkForks(network operations.Network) error {
	rows := forkRows(network.Forks)
	if len(rows) == 0 {
		fmt.Printf("No forks advertised for %q.\n", network.ID)

		return nil
	}

	printTable([]string{"LAYER", "FORK", "ACTIVATION"}, rows)

	return nil
}

func printNetworkClients(network operations.Network) error {
	rows := imageRows(network.Clients)
	if len(rows) == 0 {
		fmt.Printf("No client images advertised for %q.\n", network.ID)

		return nil
	}

	printTable([]string{"CLIENT", "VERSION"}, rows)

	return nil
}

func printNetworkEndpoints(network operations.Network) error {
	rows := endpointRows(network.Endpoints)
	if len(rows) == 0 {
		fmt.Printf("No service endpoints advertised for %q.\n", network.ID)

		return nil
	}

	printTable([]string{"SERVICE", "URL"}, rows)

	return nil
}

func nonZero(value uint64) string {
	if value == 0 {
		return ""
	}

	return strconv.FormatUint(value, 10)
}

func forkRows(forks *operations.NetworkForks) [][]string {
	if forks == nil {
		return nil
	}

	type fork struct {
		name       string
		point      uint64
		activation string
	}

	activation := func(point string, at, timestamp uint64) string {
		text := fmt.Sprintf("%s %d", point, at)
		if timestamp != 0 {
			text += fmt.Sprintf(" (ts %d)", timestamp)
		}

		return text
	}

	consensus := make([]fork, 0, len(forks.Consensus))
	for name, f := range forks.Consensus {
		consensus = append(consensus, fork{name, f.Epoch, activation("epoch", f.Epoch, f.Timestamp)})
	}

	execution := make([]fork, 0, len(forks.Execution))
	for name, f := range forks.Execution {
		execution = append(execution, fork{name, f.Block, activation("block", f.Block, f.Timestamp)})
	}

	var rows [][]string

	for _, layer := range []struct {
		label string
		forks []fork
	}{{"consensus", consensus}, {"execution", execution}} {
		sort.Slice(layer.forks, func(i, j int) bool {
			a, b := layer.forks[i], layer.forks[j]
			if a.point != b.point {
				return a.point < b.point
			}

			return a.name < b.name
		})

		for _, f := range layer.forks {
			rows = append(rows, []string{layer.label, f.name, f.activation})
		}
	}

	return rows
}

func imageRows(images []operations.NetworkImage) [][]string {
	rows := make([][]string, 0, len(images))
	for _, image := range images {
		rows = append(rows, []string{image.Name, image.Version})
	}

	return rows
}

func endpointRows(endpoints map[string]string) [][]string {
	rows := make([][]string, 0, len(endpoints))
	for service, url := range endpoints {
		rows = append(rows, []string{service, url})
	}

	sort.Slice(rows, func(i, j int) bool {
		return rows[i][0] < rows[j][0]
	})

	return rows
}

func printNetworks(networks []operations.NetworkSummary, empty string) error {
	if len(networks) == 0 {
		fmt.Println(empty)

		return nil
	}

	rows := make([][]string, 0, len(networks))
	for _, network := range networks {
		group := network.DevnetGroup
		if group == "" {
			group = "-"
		}

		rows = append(rows, []string{network.ID, network.Name, network.Status, nonZero(network.ChainID), group})
	}

	sort.Slice(rows, func(i, j int) bool {
		return rows[i][0] < rows[j][0]
	})

	printTable([]string{"ID", "NAME", "STATUS", "CHAIN_ID", "DEVNET_GROUP"}, rows)
	fmt.Println("\nSource: Cartographoor")

	return nil
}
