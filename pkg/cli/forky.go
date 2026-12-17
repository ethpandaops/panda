package cli

import (
	"fmt"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var forkyCmd = &cobra.Command{
	GroupID: groupDirect,
	Use:     "forky",
	Short:   "Query Forky fork-choice snapshots",
	Long: `Query Forky for fork-choice snapshots (frames) captured from beacon nodes.

Examples:
  panda forky networks
  panda forky now mainnet
  panda forky spec mainnet
  panda forky frames mainnet --slot 7654321
  panda forky frames mainnet --event-source xatu_reorg_event --limit 10
  panda forky frame mainnet 0d2855c9-cf83-4b0a-9d83-041f25d39bd5
  panda forky nodes mainnet
  panda forky labels mainnet
  panda forky link frame mainnet 0d2855c9-cf83-4b0a-9d83-041f25d39bd5`,
}

type forkyFilterFlags struct {
	args  operations.ForkyFilterArgs
	slot  int64
	epoch int64
}

func init() {
	rootCmd.AddCommand(forkyCmd)

	forkyCmd.AddCommand(
		forkyNetworksCmd,
		forkyNowCmd,
		forkySpecCmd,
		forkyFramesCmd,
		forkyFrameCmd,
		forkyNodesCmd,
		forkySlotsCmd,
		forkyEpochsCmd,
		forkyLabelsCmd,
		forkyLinkCmd,
	)

	forkyLinkCmd.AddCommand(forkyLinkFrameCmd, forkyLinkNodeCmd)

	for _, cmd := range []*cobra.Command{
		forkyNowCmd,
		forkySpecCmd,
		forkyFramesCmd,
		forkyFrameCmd,
		forkyNodesCmd,
		forkySlotsCmd,
		forkyEpochsCmd,
		forkyLabelsCmd,
		forkyLinkFrameCmd,
		forkyLinkNodeCmd,
	} {
		cmd.ValidArgsFunction = completeForkyNetworkNames
	}
}

func registerForkyFilterFlags(cmd *cobra.Command, flags *forkyFilterFlags) {
	cmd.Flags().StringVar(&flags.args.Node, "node", "", "Filter by node name")
	cmd.Flags().Int64Var(&flags.slot, "slot", -1, "Filter by wall-clock slot")
	cmd.Flags().Int64Var(&flags.epoch, "epoch", -1, "Filter by wall-clock epoch")
	cmd.Flags().StringArrayVar(&flags.args.Labels, "label", nil, "Filter by label (repeatable, all must match)")
	cmd.Flags().StringVar(&flags.args.ConsensusClient, "client", "", "Filter by consensus client (e.g. lighthouse)")
	cmd.Flags().StringVar(&flags.args.EventSource, "event-source", "",
		"Filter by event source (beacon_node, xatu_polling, xatu_reorg_event)")
	cmd.Flags().StringVar(&flags.args.Before, "before", "", "Only frames fetched at or before this RFC 3339 time")
	cmd.Flags().StringVar(&flags.args.After, "after", "", "Only frames fetched at or after this RFC 3339 time")
	cmd.Flags().Uint64Var(&flags.args.Offset, "offset", 0, "Pagination offset")
	cmd.Flags().Uint64Var(&flags.args.Limit, "limit", 100, "Maximum results to return")
}

func (f *forkyFilterFlags) operationArgs(positional []string) (operations.ForkyFilterArgs, error) {
	args := f.args
	args.Network = positional[0]

	if f.slot >= 0 {
		slot := uint64(f.slot)
		args.Slot = &slot
	}

	if f.epoch >= 0 {
		epoch := uint64(f.epoch)
		args.Epoch = &epoch
	}

	return args, nil
}

func forkyNetworkArgs(args []string) (operations.ServiceNetworkArgs, error) {
	return operations.ServiceNetworkArgs{Network: args[0]}, nil
}

var forkyNetworksCmd = serviceNetworksCmd("List networks with Forky instances", operations.ForkyListNetworks, "No networks with Forky instances found.")

var forkyNowCmd = adapt(&cobra.Command{
	Use:   "now <network>",
	Short: "Get the network's current wall-clock slot and epoch",
	Args:  cobra.ExactArgs(1),
}, operations.ForkyGetNow, forkyNetworkArgs, func(now operations.ForkyNow) error {
	printKeyValue([][2]string{
		{"Slot", strconv.FormatUint(now.Slot, 10)},
		{"Epoch", strconv.FormatUint(now.Epoch, 10)},
	})

	return nil
})

var forkySpecCmd = adapt(&cobra.Command{
	Use:   "spec <network>",
	Short: "Get the network's chain spec",
	Args:  cobra.ExactArgs(1),
}, operations.ForkyGetSpec, forkyNetworkArgs, func(spec operations.ForkySpec) error {
	printKeyValue([][2]string{
		{"Network", spec.NetworkName},
		{"Seconds per slot", strconv.FormatUint(spec.Spec.SecondsPerSlot, 10)},
		{"Slots per epoch", strconv.FormatUint(spec.Spec.SlotsPerEpoch, 10)},
		{"Genesis time", spec.Spec.GenesisTime.UTC().Format(time.RFC3339)},
	})

	return nil
})

var forkyFramesFilter forkyFilterFlags

var forkyFramesCmd = adapt(&cobra.Command{
	Use:   "frames <network>",
	Short: "List fork-choice frame metadata",
	Args:  cobra.ExactArgs(1),
}, operations.ForkyListFrames, forkyFramesFilter.operationArgs, func(page operations.ForkyFrames) error {
	if len(page.Frames) == 0 {
		fmt.Println("No frames found.")

		return nil
	}

	fmt.Printf("Frames (%d total):\n", page.Total)

	for _, frame := range page.Frames {
		fmt.Printf("  %s  slot=%d  node=%s  client=%s  source=%s  fetched=%s\n",
			frame.ID, frame.WallClockSlot, frame.Node, frame.ConsensusClient, frame.EventSource,
			frame.FetchedAt.UTC().Format(time.RFC3339))
	}

	return nil
})

var forkyFrameCmd = adapt(&cobra.Command{
	Use:   "frame <network> <frame-id>",
	Short: "Get a full fork-choice frame by ID (always JSON)",
	Args:  cobra.ExactArgs(2),
}, operations.ForkyGetFrame, forkyFrameArgs, printValueJSON[operations.ForkyFrame])

func forkyFrameArgs(args []string) (operations.ForkyFrameArgs, error) {
	return operations.ForkyFrameArgs{Network: args[0], FrameID: args[1]}, nil
}

var forkyNodesFilter forkyFilterFlags

var forkyNodesCmd = adapt(&cobra.Command{
	Use:   "nodes <network>",
	Short: "List nodes with captured frames",
	Args:  cobra.ExactArgs(1),
}, operations.ForkyListNodes, forkyNodesFilter.operationArgs, func(page operations.ForkyNodes) error {
	return printForkyValues(page.Nodes, "No nodes found.")
})

var forkySlotsFilter forkyFilterFlags

var forkySlotsCmd = adapt(&cobra.Command{
	Use:   "slots <network>",
	Short: "List slots with captured frames",
	Args:  cobra.ExactArgs(1),
}, operations.ForkyListSlots, forkySlotsFilter.operationArgs, func(page operations.ForkySlots) error {
	return printForkyValues(page.Slots, "No slots found.")
})

var forkyEpochsFilter forkyFilterFlags

var forkyEpochsCmd = adapt(&cobra.Command{
	Use:   "epochs <network>",
	Short: "List epochs with captured frames",
	Args:  cobra.ExactArgs(1),
}, operations.ForkyListEpochs, forkyEpochsFilter.operationArgs, func(page operations.ForkyEpochs) error {
	return printForkyValues(page.Epochs, "No epochs found.")
})

var forkyLabelsFilter forkyFilterFlags

var forkyLabelsCmd = adapt(&cobra.Command{
	Use:   "labels <network>",
	Short: "List labels on captured frames",
	Args:  cobra.ExactArgs(1),
}, operations.ForkyListLabels, forkyLabelsFilter.operationArgs, func(page operations.ForkyLabels) error {
	return printForkyValues(page.Labels, "No labels found.")
})

var forkyLinkCmd = &cobra.Command{
	Use:   "link",
	Short: "Print Forky UI URLs for frames and nodes",
}

var forkyLinkFrameCmd = adapt(&cobra.Command{
	Use:   "frame <network> <frame-id>",
	Short: "Print the Forky UI URL of a fork-choice frame",
	Args:  cobra.ExactArgs(2),
}, operations.ForkyLinkFrame, forkyFrameArgs, printLink)

var forkyLinkNodeCmd = adapt(&cobra.Command{
	Use:   "node <network> <node>",
	Short: "Print the Forky UI URL of a node's frames",
	Args:  cobra.ExactArgs(2),
}, operations.ForkyLinkNode, func(args []string) (operations.ForkyLinkNodeArgs, error) {
	return operations.ForkyLinkNodeArgs{Network: args[0], Node: args[1]}, nil
}, printLink)

func init() {
	registerForkyFilterFlags(forkyFramesCmd, &forkyFramesFilter)
	registerForkyFilterFlags(forkyNodesCmd, &forkyNodesFilter)
	registerForkyFilterFlags(forkySlotsCmd, &forkySlotsFilter)
	registerForkyFilterFlags(forkyEpochsCmd, &forkyEpochsFilter)
	registerForkyFilterFlags(forkyLabelsCmd, &forkyLabelsFilter)
}

func printForkyValues[V any](values []V, empty string) error {
	if len(values) == 0 {
		fmt.Println(empty)

		return nil
	}

	for _, value := range values {
		fmt.Println(value)
	}

	return nil
}

func formatJSONNumber(value any) string {
	number, ok := value.(float64)
	if !ok {
		return fmt.Sprintf("%v", value)
	}

	if number == float64(int64(number)) {
		return strconv.FormatInt(int64(number), 10)
	}

	return strconv.FormatFloat(number, 'f', -1, 64)
}
