package cli

import (
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var blockArchiveCmd = &cobra.Command{
	GroupID: groupDirect,
	Use:     "block-archive",
	Short:   "Fetch raw beacon blocks from the block archive",
	Long: `Fetch canonical beacon blocks (SSZ or decoded JSON) from the public block archive.

Block-root lookups are intended to be sourced from clickhouse (clickhouse-raw) — this
command group is the raw-data fetcher, not a search/index API.

Examples:
  panda block-archive networks
  panda block-archive download mainnet 9000000 0x... --out block.ssz
  panda block-archive get mainnet 9000000 0x...
  panda block-archive link mainnet 9000000 0x...`,
}

var blockArchiveNetworksAll bool

var blockArchiveNetworksCmd = adapt(&cobra.Command{
	Use:   "networks",
	Short: "List networks served by the archive (active by default; use --all to include inactive)",
	Args:  cobra.NoArgs,
}, operations.BlockArchiveListNetworks, func([]string) (operations.BlockArchiveListNetworksArgs, error) {
	if blockArchiveNetworksAll {
		return operations.BlockArchiveListNetworksArgs{}, nil
	}

	active := true

	return operations.BlockArchiveListNetworksArgs{Active: &active}, nil
}, func(networks operations.BlockArchiveNetworks) error {
	if len(networks.Networks) == 0 {
		fmt.Println("No networks reported by the block archive.")

		return nil
	}

	rows := make([][]string, 0, len(networks.Networks))
	for _, network := range networks.Networks {
		polling := "no"
		if network.Polling {
			polling = "yes"
		}

		rows = append(rows, []string{network.Name, network.Status, polling, network.Source})
	}

	printTable([]string{"NETWORK", "STATUS", "POLLING", "SOURCE"}, rows)

	return nil
})

var blockArchiveDownloadOut string

var blockArchiveDownloadCmd = &cobra.Command{
	Use:   "download <network> <slot> <block-root>",
	Short: "Download the SSZ bytes for a block",
	Long: `Download the SSZ bytes for a block.

Use --out to write the bytes to a local file; otherwise bytes are written to stdout.`,
	Args: cobra.ExactArgs(3),
	RunE: func(cmd *cobra.Command, args []string) error {
		blockArgs, err := blockArchiveBlockArgs(args)
		if err != nil {
			return err
		}

		res, err := call(commandContext(cmd), operations.BlockArchiveDownloadSSZ, blockArgs)
		if err != nil {
			return err
		}

		if blockArchiveDownloadOut == "" || blockArchiveDownloadOut == "-" {
			return writeMedia(res.value)
		}

		if err := os.WriteFile(blockArchiveDownloadOut, res.raw, 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", blockArchiveDownloadOut, err)
		}

		fmt.Fprintf(os.Stderr, "wrote %d bytes to %s\n", len(res.raw), blockArchiveDownloadOut)

		return nil
	},
}

var blockArchiveGetCmd = adapt(&cobra.Command{
	Use:   "get <network> <slot> <block-root>",
	Short: "Get the decoded JSON SignedBeaconBlock and its fork (always JSON)",
	Args:  cobra.ExactArgs(3),
}, operations.BlockArchiveGetBlockJSON, blockArchiveBlockArgs, func(media operations.Media) error {
	data, err := io.ReadAll(media.Body)
	if err != nil {
		return err
	}

	return printJSONBytes(data)
})

var blockArchiveLinkCmd = adapt(&cobra.Command{
	Use:   "link <network> <slot> <block-root>",
	Short: "Print a browser link for a (network, slot, block_root)",
	Args:  cobra.ExactArgs(3),
}, operations.BlockArchiveLink, blockArchiveBlockArgs, func(link operations.BlockArchiveBlockLink) error {
	fmt.Println(link.URL)

	return nil
})

func blockArchiveBlockArgs(args []string) (operations.BlockArchiveBlockArgs, error) {
	slot, err := strconv.ParseUint(args[1], 10, 64)
	if err != nil {
		return operations.BlockArchiveBlockArgs{}, fmt.Errorf("slot must be a non-negative integer, got %q", args[1])
	}

	return operations.BlockArchiveBlockArgs{Network: args[0], Slot: slot, BlockRoot: args[2]}, nil
}

func init() {
	rootCmd.AddCommand(blockArchiveCmd)

	blockArchiveDownloadCmd.Flags().StringVar(&blockArchiveDownloadOut, "out", "",
		"Output file (default: stdout)")
	blockArchiveNetworksCmd.Flags().BoolVar(&blockArchiveNetworksAll, "all", false,
		"Include inactive networks the archive has historical blocks for")

	covers(blockArchiveDownloadCmd, operations.BlockArchiveDownloadSSZ.Definition)

	blockArchiveCmd.AddCommand(
		blockArchiveNetworksCmd,
		blockArchiveDownloadCmd,
		blockArchiveGetCmd,
		blockArchiveLinkCmd,
	)
}
