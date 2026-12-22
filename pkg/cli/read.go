package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

var readCmd = &cobra.Command{
	GroupID: groupWorkflow,
	Use:     "read <ref>",
	Short:   "Read the full content of a search result by its ref URI",
	Long: `Read the full content of a search result by its ref URI.

Refs are returned by 'panda search' as "Read full content: panda read <ref>".

Supported ref schemes:
  runbooks://{filename-stem}    Full runbook markdown
  eips://{number}               Full EIP content
  consensus-specs://{fork}/{topic}  Full consensus spec document

Examples:
  panda read runbooks://debug_ethereum_network
  panda read eips://4844
  panda read consensus-specs://deneb/beacon-chain`,
	Args: cobra.ExactArgs(1),
	RunE: runRead,
}

func init() {
	rootCmd.AddCommand(readCmd)
}

func runRead(cmd *cobra.Command, args []string) error {
	ref := strings.TrimSpace(args[0])
	if ref == "" {
		return fmt.Errorf("ref URI is required")
	}

	response, err := readResource(commandContext(cmd), ref)
	if err != nil {
		return err
	}

	return writeText([]byte(response))
}
