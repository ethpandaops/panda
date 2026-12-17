package cli

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var tracoorCmd = &cobra.Command{
	GroupID: groupDirect,
	Use:     "tracoor",
	Short:   "Query Tracoor forensics archives: beacon states, bad blocks/blobs, execution traces",
	Long: `Query Tracoor, the forensics archive that captures beacon states and
blocks, invalid ("bad") beacon blocks and blob sidecars rejected from
gossip, execution debug traces, and invalid execution blocks from a fleet
of nodes.

Listings return capture metadata; raw artifacts (SSZ/JSON, possibly gzip)
are served from the URL printed by 'panda tracoor url'.

Artifact types: beacon_state, beacon_block, beacon_bad_block,
beacon_bad_blob, execution_block_trace, execution_bad_block.

Examples:
  panda tracoor networks
  panda tracoor states mainnet --slot 14535165
  panda tracoor bad-blocks mainnet --after 2026-06-01T00:00:00Z
  panda tracoor bad-blocks mainnet --count
  panda tracoor count mainnet execution_bad_block --after 2026-06-01T00:00:00Z
  panda tracoor traces mainnet --block-number 23000000
  panda tracoor unique mainnet beacon_state node beacon_implementation
  panda tracoor url mainnet beacon_state <id>
  panda tracoor link mainnet beacon_bad_block`,
}

type tracoorFilterFlags struct {
	node           string
	nodeVersion    string
	implementation string
	before         string
	after          string
	slot           int64
	epoch          int64
	root           string
	index          int64
	blockNumber    int64
	blockHash      string
	extraData      string
}

type tracoorListFlags struct {
	filters tracoorFilterFlags
	id      string
	offset  uint64
	limit   uint64
	orderBy string
	count   bool
}

type tracoorListSpec struct {
	use            string
	short          string
	artifact       string
	rootFlag       string
	execution      bool
	indexFlag      bool
	extraDataFlag  bool
	implementation string
}

var tracoorListSpecs = []tracoorListSpec{
	{
		use: "states <network>", short: "List captured beacon states (SSZ snapshots)",
		artifact: "beacon_state", rootFlag: "state_root", implementation: "beacon_implementation",
	},
	{
		use: "blocks <network>", short: "List captured beacon blocks",
		artifact: "beacon_block", rootFlag: "block_root", implementation: "beacon_implementation",
	},
	{
		use: "bad-blocks <network>", short: "List invalid beacon blocks rejected from gossip",
		artifact: "beacon_bad_block", rootFlag: "block_root", implementation: "beacon_implementation",
	},
	{
		use: "bad-blobs <network>", short: "List invalid blob sidecars rejected from gossip",
		artifact: "beacon_bad_blob", rootFlag: "block_root", indexFlag: true, implementation: "beacon_implementation",
	},
	{
		use: "traces <network>", short: "List execution debug_traceBlock captures",
		artifact: "execution_block_trace", execution: true, implementation: "execution_implementation",
	},
	{
		use: "bad-execution-blocks <network>", short: "List invalid execution blocks (debug_getBadBlocks)",
		artifact: "execution_bad_block", execution: true, extraDataFlag: true, implementation: "execution_implementation",
	},
}

func init() {
	rootCmd.AddCommand(tracoorCmd)

	tracoorCmd.AddCommand(
		tracoorNetworksCmd,
		tracoorConfigCmd,
		tracoorCountCmd,
		tracoorUniqueCmd,
		tracoorURLCmd,
		tracoorLinkCmd,
	)

	for _, spec := range tracoorListSpecs {
		tracoorCmd.AddCommand(newTracoorListCommand(spec))
	}

	for _, cmd := range []*cobra.Command{
		tracoorConfigCmd,
		tracoorCountCmd,
		tracoorUniqueCmd,
		tracoorURLCmd,
		tracoorLinkCmd,
	} {
		cmd.ValidArgsFunction = completeTracoorNetworkNames
	}

	registerTracoorFilterFlags(tracoorCountCmd, &tracoorCountFilters, tracoorListSpec{rootFlag: "state_root or block_root", indexFlag: true, extraDataFlag: true}, true)
}

var tracoorNetworksCmd = serviceNetworksCmd("List networks with Tracoor instances", operations.TracoorListNetworks, "No networks with Tracoor instances found.")

var tracoorConfigCmd = adapt(&cobra.Command{
	Use:   "config <network>",
	Short: "Show the instance's Ethereum network-config and tool settings (always JSON)",
	Args:  cobra.ExactArgs(1),
}, operations.TracoorGetConfig, func(args []string) (operations.ServiceNetworkArgs, error) {
	return operations.ServiceNetworkArgs{Network: args[0]}, nil
}, printValueJSON[operations.TracoorConfig])

var tracoorCountFilters tracoorFilterFlags

var tracoorCountCmd = adapt(&cobra.Command{
	Use:   "count <network> <artifact>",
	Short: "Count the captures of an artifact type that match the filters",
	Args:  cobra.ExactArgs(2),
}, operations.TracoorCountArtifacts, func(args []string) (operations.TracoorCountArtifactsArgs, error) {
	spec, err := tracoorSpec(args[1])
	if err != nil {
		return operations.TracoorCountArtifactsArgs{}, err
	}

	return tracoorCountFilters.countArgs(spec, args[0]), nil
}, printTracoorCount)

func printTracoorCount(count operations.TracoorCount) error {
	fmt.Println(count.Count)

	return nil
}

var tracoorUniqueCmd = adapt(&cobra.Command{
	Use:   "unique <network> <artifact> <field>...",
	Short: "List distinct values for fields of an artifact type (e.g. node, beacon_implementation)",
	Args:  cobra.MinimumNArgs(3),
}, operations.TracoorListUniqueValues, func(args []string) (operations.TracoorListUniqueValuesArgs, error) {
	return operations.TracoorListUniqueValuesArgs{Network: args[0], Artifact: args[1], Fields: args[2:]}, nil
}, func(values operations.TracoorUniqueValues) error {
	keys := slices.Sorted(maps.Keys(values))
	keys = slices.DeleteFunc(keys, func(key string) bool { return len(values[key]) == 0 })

	if len(keys) == 0 {
		fmt.Println("No values found.")

		return nil
	}

	for _, key := range keys {
		fmt.Printf("%s:\n", key)

		for _, value := range values[key] {
			fmt.Printf("  %s\n", printable(value))
		}
	}

	return nil
})

var tracoorURLCmd = adapt(&cobra.Command{
	Use:   "url <network> <artifact> <id>",
	Short: "Print the raw artifact download URL for a capture (SSZ/JSON, possibly gzip)",
	Args:  cobra.ExactArgs(3),
}, operations.TracoorDownloadURL, func(args []string) (operations.TracoorDownloadURLArgs, error) {
	return operations.TracoorDownloadURLArgs{Network: args[0], Artifact: args[1], ID: args[2]}, nil
}, printLink)

var tracoorLinkCmd = adapt(&cobra.Command{
	Use:   "link <network> <artifact> [id]",
	Short: "Print a deep link to an artifact listing or capture in the Tracoor web UI",
	Args:  cobra.RangeArgs(2, 3),
}, operations.TracoorLinkArtifact, func(args []string) (operations.TracoorLinkArtifactArgs, error) {
	link := operations.TracoorLinkArtifactArgs{Network: args[0], Artifact: args[1]}
	if len(args) == 3 {
		link.ID = args[2]
	}

	return link, nil
}, printLink)

func newTracoorListCommand(spec tracoorListSpec) *cobra.Command {
	flags := &tracoorListFlags{}

	cmd := &cobra.Command{
		Use:   spec.use,
		Short: spec.short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			count := flags.filters.countArgs(spec, args[0])

			if flags.count {
				res, err := call(commandContext(cmd), operations.TracoorCountArtifacts, count)
				if err != nil {
					return err
				}

				return present(res, printTracoorCount)
			}

			res, err := call(commandContext(cmd), operations.TracoorListArtifacts, flags.listArgs(count))
			if err != nil {
				return err
			}

			return present(res, func(captures operations.TracoorCaptures) error {
				printTracoorListing(spec, captures.Captures)

				return nil
			})
		},
	}

	covers(cmd, operations.TracoorListArtifacts.Definition)

	cmd.ValidArgsFunction = completeTracoorNetworkNames

	registerTracoorFilterFlags(cmd, &flags.filters, spec, false)
	cmd.Flags().StringVar(&flags.id, "id", "", "Fetch a single capture by ID")
	cmd.Flags().Uint64Var(&flags.offset, "offset", 0, "Pagination offset")
	cmd.Flags().Uint64Var(&flags.limit, "limit", 100, "Maximum captures to return")
	cmd.Flags().StringVar(&flags.orderBy, "order", "", `Sort order (default "fetched_at DESC")`)
	cmd.Flags().BoolVar(&flags.count, "count", false, "Print only the number of matching captures")

	return cmd
}

func registerTracoorFilterFlags(cmd *cobra.Command, flags *tracoorFilterFlags, spec tracoorListSpec, every bool) {
	cmd.Flags().StringVar(&flags.node, "node", "", "Filter by node name")
	cmd.Flags().StringVar(&flags.nodeVersion, "node-version", "", "Filter by node version")
	cmd.Flags().StringVar(&flags.implementation, "implementation", "", "Filter by client implementation (e.g. lighthouse, geth)")
	cmd.Flags().StringVar(&flags.before, "before", "", "Only captures fetched at or before this RFC 3339 timestamp")
	cmd.Flags().StringVar(&flags.after, "after", "", "Only captures fetched at or after this RFC 3339 timestamp")

	flags.slot, flags.epoch, flags.index, flags.blockNumber = -1, -1, -1, -1

	if every || spec.execution {
		cmd.Flags().Int64Var(&flags.blockNumber, "block-number", -1, "Filter by execution block number")
		cmd.Flags().StringVar(&flags.blockHash, "block-hash", "", "Filter by execution block hash")
	}

	if every || !spec.execution {
		cmd.Flags().Int64Var(&flags.slot, "slot", -1, "Filter by slot")
		cmd.Flags().Int64Var(&flags.epoch, "epoch", -1, "Filter by epoch")
		cmd.Flags().StringVar(&flags.root, "root", "", "Filter by "+spec.rootFlag)
	}

	if spec.indexFlag {
		cmd.Flags().Int64Var(&flags.index, "index", -1, "Filter by blob index")
	}

	if spec.extraDataFlag {
		cmd.Flags().StringVar(&flags.extraData, "extra-data", "", "Filter by block extra-data string")
	}
}

func tracoorSpec(artifact string) (tracoorListSpec, error) {
	names := make([]string, 0, len(tracoorListSpecs))

	for _, spec := range tracoorListSpecs {
		if spec.artifact == artifact {
			return spec, nil
		}

		names = append(names, spec.artifact)
	}

	return tracoorListSpec{}, fmt.Errorf("unknown artifact %q; one of %s", artifact, strings.Join(names, ", "))
}

func tracoorUint(value int64) *uint64 {
	if value < 0 {
		return nil
	}

	u := uint64(value)

	return &u
}

func (f *tracoorFilterFlags) countArgs(spec tracoorListSpec, network string) operations.TracoorCountArtifactsArgs {
	args := operations.TracoorCountArtifactsArgs{
		Network:        network,
		Artifact:       spec.artifact,
		Node:           f.node,
		NodeVersion:    f.nodeVersion,
		Before:         f.before,
		After:          f.after,
		Slot:           tracoorUint(f.slot),
		Epoch:          tracoorUint(f.epoch),
		Index:          tracoorUint(f.index),
		BlockNumber:    tracoorUint(f.blockNumber),
		BlockHash:      f.blockHash,
		BlockExtraData: f.extraData,
	}

	if spec.execution {
		args.ExecutionImplementation = f.implementation
	} else {
		args.BeaconImplementation = f.implementation
	}

	if spec.rootFlag == "state_root" {
		args.StateRoot = f.root
	} else {
		args.BlockRoot = f.root
	}

	return args
}

func (f *tracoorListFlags) listArgs(filters operations.TracoorCountArtifactsArgs) operations.TracoorListArtifactsArgs {
	return operations.TracoorListArtifactsArgs{
		Network:                 filters.Network,
		Artifact:                filters.Artifact,
		Node:                    filters.Node,
		NodeVersion:             filters.NodeVersion,
		Before:                  filters.Before,
		After:                   filters.After,
		BeaconImplementation:    filters.BeaconImplementation,
		Slot:                    filters.Slot,
		Epoch:                   filters.Epoch,
		StateRoot:               filters.StateRoot,
		BlockRoot:               filters.BlockRoot,
		Index:                   filters.Index,
		ExecutionImplementation: filters.ExecutionImplementation,
		BlockNumber:             filters.BlockNumber,
		BlockHash:               filters.BlockHash,
		BlockExtraData:          filters.BlockExtraData,
		ID:                      f.id,
		Limit:                   f.limit,
		Offset:                  f.offset,
		OrderBy:                 f.orderBy,
	}
}

func printTracoorListing(spec tracoorListSpec, captures []operations.TracoorCapture) {
	if len(captures) == 0 {
		fmt.Println("No captures found.")

		return
	}

	for _, capture := range captures {
		if spec.execution {
			fmt.Printf("  block=%s  %s (%s)  hash=%s  id=%s  fetched_at=%s\n",
				capture.BlockNumber, capture.Node, capture.ExecutionImplementation,
				capture.BlockHash, capture.ID, capture.FetchedAt)

			continue
		}

		root := capture.StateRoot
		if root == "" {
			root = capture.BlockRoot
		}

		extra := ""
		if capture.Index != "" {
			extra = "  index=" + capture.Index
		}

		fmt.Printf("  slot=%s%s  %s (%s)  root=%s  id=%s  fetched_at=%s\n",
			capture.Slot, extra, capture.Node, capture.BeaconImplementation,
			root, capture.ID, capture.FetchedAt)
	}
}
