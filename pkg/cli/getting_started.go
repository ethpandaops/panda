package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var gettingStartedCmd = &cobra.Command{
	GroupID: groupDiscovery,
	Use:     "getting-started",
	Short:   "Show the getting started guide",
	Long: `Display the getting started guide: workflow and data discovery pointers.
Per-dataset syntax rules live in 'panda datasets <name>'.

Examples:
  panda getting-started
  panda getting-started -o json`,
	RunE: runGettingStarted,
}

func init() {
	recipe(gettingStartedCmd, operations.ResourcesRead.Definition)
	rootCmd.AddCommand(gettingStartedCmd)
}

func runGettingStarted(cmd *cobra.Command, _ []string) error {
	response, err := readResource(commandContext(cmd), "panda://getting-started")
	if err != nil {
		return fmt.Errorf("reading getting-started guide: %w", err)
	}

	if isJSON() {
		return printJSON(response)
	}

	fmt.Print(response.Content)

	return nil
}
