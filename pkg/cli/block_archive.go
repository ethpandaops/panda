package cli

import (
	"fmt"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var blockArchiveCmd = holder(&cobra.Command{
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
})

var blockArchiveDownloadOut string

var blockArchiveDownloadCmd = recipe(&cobra.Command{
	Use:   "download <network> <slot> <block-root>",
	Short: "Download the SSZ bytes for a block",
	Long: `Download the SSZ bytes for a block.

Use --out to write the bytes to a local file; otherwise bytes are written to stdout.`,
	Args: cobra.ExactArgs(3),
	RunE: func(cmd *cobra.Command, args []string) error {
		slot, err := strconv.ParseUint(args[1], 10, 64)
		if err != nil {
			return fmt.Errorf("slot must be a non-negative integer, got %q", args[1])
		}

		res, err := call(commandContext(cmd), operations.BlockArchiveDownloadSSZ, operations.BlockArchiveBlockArgs{
			Network: args[0], Slot: slot, BlockRoot: args[2],
		})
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
}, operations.BlockArchiveDownloadSSZ.Definition)

func init() {
	rootCmd.AddCommand(blockArchiveCmd)
	blockArchiveCmd.AddCommand(blockArchiveDownloadCmd)

	blockArchiveDownloadCmd.Flags().StringVar(&blockArchiveDownloadOut, "out", "", "Output file (default: stdout)")
}
