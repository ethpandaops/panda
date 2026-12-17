package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var cbtCmd = &cobra.Command{
	GroupID: groupDirect,
	Use:     "cbt",
	Short:   "Query CBT pipeline status: models, table bounds, coverage",
	Long: `Query CBT, the transformation pipeline that builds the pre-aggregated
analytics tables (fct_*, int_*, dim_*). Model IDs are database.table.

Incremental transformations track processed (position, interval) ranges; the
position unit depends on the model's interval type (unix seconds for
slot-type models, block number for block-type models — see 'panda cbt
intervals').

Examples:
  panda cbt networks
  panda cbt models mainnet --search fct_block
  panda cbt bounds mainnet
  panda cbt bounds mainnet default.canonical_beacon_block
  panda cbt transformations mainnet --type incremental
  panda cbt transformation mainnet mainnet.fct_block
  panda cbt coverage mainnet mainnet.fct_block
  panda cbt coverage mainnet mainnet.fct_block --at 1749600000
  panda cbt runs mainnet
  panda cbt link mainnet mainnet.fct_block`,
}

var (
	cbtModelsType       string
	cbtModelsDatabase   string
	cbtModelsSearch     string
	cbtExternalDatabase string
	cbtTransformsType   string
	cbtTransformsDB     string
	cbtTransformsState  string
	cbtCoverageAt       int64
)

func init() {
	rootCmd.AddCommand(cbtCmd)

	cbtCmd.AddCommand(
		cbtNetworksCmd,
		cbtModelsCmd,
		cbtExternalCmd,
		cbtBoundsCmd,
		cbtTransformationsCmd,
		cbtTransformationCmd,
		cbtCoverageCmd,
		cbtRunsCmd,
		cbtIntervalsCmd,
		cbtLinkCmd,
	)

	for _, cmd := range []*cobra.Command{
		cbtModelsCmd,
		cbtExternalCmd,
		cbtBoundsCmd,
		cbtTransformationsCmd,
		cbtTransformationCmd,
		cbtCoverageCmd,
		cbtRunsCmd,
		cbtIntervalsCmd,
		cbtLinkCmd,
	} {
		cmd.ValidArgsFunction = completeCBTNetworkNames
	}

	cbtModelsCmd.Flags().StringVar(&cbtModelsType, "type", "", "Filter by model type (external, transformation)")
	cbtModelsCmd.Flags().StringVar(&cbtModelsDatabase, "database", "", "Filter by database")
	cbtModelsCmd.Flags().StringVar(&cbtModelsSearch, "search", "", "Search models by name")

	cbtExternalCmd.Flags().StringVar(&cbtExternalDatabase, "database", "", "Filter the listing by database")

	cbtTransformationsCmd.Flags().StringVar(&cbtTransformsType, "type", "", "Filter by type (scheduled, incremental)")
	cbtTransformationsCmd.Flags().StringVar(&cbtTransformsDB, "database", "", "Filter by database")
	cbtTransformationsCmd.Flags().StringVar(&cbtTransformsState, "status", "", "Filter by status (success, failed, running, pending)")

	cbtCoverageCmd.Flags().Int64Var(&cbtCoverageAt, "at", -1,
		"Debug a specific position: explain coverage, dependency bounds, and blocking gaps (requires a model ID)")

	covers(cbtExternalCmd, operations.CBTListExternalModels.Definition, operations.CBTGetExternalModel.Definition)
	covers(cbtBoundsCmd, operations.CBTGetExternalBounds.Definition)
	covers(cbtCoverageCmd, operations.CBTGetTransformationCoverage.Definition, operations.CBTDebugCoverage.Definition)
}

func completeCBTNetworkNames(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	res, err := call(commandContext(cmd), operations.CBTListNetworks, operations.CBTListNetworksArgs{})
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	names := make([]string, 0, len(res.value.Networks))
	for _, network := range res.value.Networks {
		names = append(names, network.Name)
	}

	return names, cobra.ShellCompDirectiveNoFileComp
}

var cbtNetworksCmd = adapt(&cobra.Command{
	Use:   "networks",
	Short: "List networks with CBT instances",
	Args:  cobra.NoArgs,
}, operations.CBTListNetworks, func([]string) (operations.CBTListNetworksArgs, error) {
	return operations.CBTListNetworksArgs{}, nil
}, func(networks operations.CBTNetworks) error {
	if len(networks.Networks) == 0 {
		fmt.Println("No networks with CBT instances found.")

		return nil
	}

	rows := make([][]string, 0, len(networks.Networks))
	for _, network := range networks.Networks {
		rows = append(rows, []string{network.Name, network.URL})
	}

	printTable([]string{"NETWORK", "URL"}, rows)

	return nil
})

var cbtModelsCmd = adapt(&cobra.Command{
	Use:   "models <network>",
	Short: "List data models (external sources and transformations)",
	Args:  cobra.ExactArgs(1),
}, operations.CBTListModels, func(args []string) (operations.CBTListModelsArgs, error) {
	return operations.CBTListModelsArgs{Network: args[0], Type: cbtModelsType, Database: cbtModelsDatabase, Search: cbtModelsSearch}, nil
}, func(models operations.CBTModels) error {
	if len(models.Models) == 0 {
		fmt.Println("No models found.")

		return nil
	}

	fmt.Printf("Models (%d total):\n", models.Total)

	for _, model := range models.Models {
		fmt.Printf("  %s  (%s)\n", model.ID, model.Type)
	}

	return nil
})

var cbtExternalCmd = &cobra.Command{
	Use:   "external <network> [id]",
	Short: "List external source models, or get one by ID (detail is always JSON)",
	Args:  cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 2 {
			res, err := call(commandContext(cmd), operations.CBTGetExternalModel, operations.CBTModelArgs{Network: args[0], ID: args[1]})
			if err != nil {
				return err
			}

			return printJSON(res.value)
		}

		res, err := call(commandContext(cmd), operations.CBTListExternalModels, operations.CBTListExternalModelsArgs{
			Network: args[0], Database: cbtExternalDatabase,
		})
		if err != nil {
			return err
		}

		return present(res, func(models operations.CBTExternalModels) error {
			if len(models.Models) == 0 {
				fmt.Println("No external models found.")

				return nil
			}

			fmt.Printf("External models (%d total):\n", models.Total)

			for _, model := range models.Models {
				fmt.Printf("  %s\n", model.ID)
			}

			return nil
		})
	},
}

var cbtBoundsCmd = &cobra.Command{
	Use:   "bounds <network> [id]",
	Short: "Show min/max available positions for external source models",
	Args:  cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		opArgs := operations.CBTExternalBoundsArgs{Network: args[0]}
		if len(args) == 2 {
			opArgs.ID = args[1]
		}

		res, err := call(commandContext(cmd), operations.CBTGetExternalBounds, opArgs)
		if err != nil {
			if opArgs.ID != "" {
				return fmt.Errorf(
					"%w\n\n  hint: 'bounds' covers external source models; for transformations (fct_*/int_*/dim_*) use 'panda cbt coverage %s %s'",
					err, args[0], args[1])
			}

			return err
		}

		return present(res, func(bounds operations.CBTExternalBoundsList) error {
			if len(bounds.Bounds) == 0 {
				fmt.Println("No external bounds found.")

				return nil
			}

			for _, entry := range bounds.Bounds {
				fmt.Printf("  %s  %d..%d%s  last_scan=%s\n",
					entry.ID, entry.Min, entry.Max, formatCBTRangeTime(entry.Min, entry.Max), formatCBTTime(entry.LastIncrementalScan))
			}

			return nil
		})
	},
}

var cbtTransformationsCmd = adapt(&cobra.Command{
	Use:   "transformations <network>",
	Short: "List transformations",
	Args:  cobra.ExactArgs(1),
}, operations.CBTListTransformations, func(args []string) (operations.CBTListTransformationsArgs, error) {
	return operations.CBTListTransformationsArgs{
		Network: args[0], Type: cbtTransformsType, Database: cbtTransformsDB, Status: cbtTransformsState,
	}, nil
}, func(transformations operations.CBTTransformations) error {
	if len(transformations.Models) == 0 {
		fmt.Println("No transformations found.")

		return nil
	}

	fmt.Printf("Transformations (%d total):\n", transformations.Total)

	for _, model := range transformations.Models {
		fmt.Printf("  %s  (%s)\n", model.ID, model.Type)
	}

	return nil
})

var cbtTransformationCmd = adapt(&cobra.Command{
	Use:   "transformation <network> <id>",
	Short: "Get a transformation's definition: SQL, schedules, dependencies (always JSON)",
	Args:  cobra.ExactArgs(2),
}, operations.CBTGetTransformation, func(args []string) (operations.CBTModelArgs, error) {
	return operations.CBTModelArgs{Network: args[0], ID: args[1]}, nil
}, func(transformation operations.CBTTransformation) error {
	return printJSON(transformation)
})

var cbtCoverageCmd = &cobra.Command{
	Use:   "coverage <network> [id]",
	Short: "Show processed (position, interval) ranges for transformations",
	Args:  cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		if cbtCoverageAt >= 0 {
			if len(args) != 2 {
				return fmt.Errorf("--at requires a model ID")
			}

			res, err := call(commandContext(cmd), operations.CBTDebugCoverage, operations.CBTDebugCoverageArgs{
				Network: args[0], ID: args[1], Position: uint64(cbtCoverageAt),
			})
			if err != nil {
				return err
			}

			return printJSON(res.value)
		}

		opArgs := operations.CBTTransformationsArgs{Network: args[0]}
		if len(args) == 2 {
			opArgs.ID = args[1]
		}

		res, err := call(commandContext(cmd), operations.CBTGetTransformationCoverage, opArgs)
		if err != nil {
			if opArgs.ID != "" {
				return fmt.Errorf(
					"%w\n\n  hint: 'coverage' covers transformations; for external source tables use 'panda cbt bounds %s %s'",
					err, args[0], args[1])
			}

			return err
		}

		return present(res, func(coverage operations.CBTCoverageList) error {
			if len(coverage.Coverage) == 0 {
				fmt.Println("No coverage found.")

				return nil
			}

			for _, entry := range coverage.Coverage {
				fmt.Printf("  %s\n", entry.ID)

				if len(entry.Ranges) > 1 {
					fmt.Printf("    (%d ranges — gaps between them are unprocessed)\n", len(entry.Ranges))
				}

				for _, r := range entry.Ranges {
					fmt.Printf("    position=%d interval=%d%s\n", r.Position, r.Interval, formatCBTRangeTime(r.Position, r.Position+r.Interval))
				}
			}

			return nil
		})
	},
}

var cbtRunsCmd = adapt(&cobra.Command{
	Use:   "runs <network> [id]",
	Short: "Show last-run times for scheduled transformations",
	Args:  cobra.RangeArgs(1, 2),
}, operations.CBTGetScheduledRuns, func(args []string) (operations.CBTTransformationsArgs, error) {
	opArgs := operations.CBTTransformationsArgs{Network: args[0]}
	if len(args) == 2 {
		opArgs.ID = args[1]
	}

	return opArgs, nil
}, func(runs operations.CBTScheduledRuns) error {
	if len(runs.Runs) == 0 {
		fmt.Println("No scheduled runs found.")

		return nil
	}

	for _, run := range runs.Runs {
		fmt.Printf("  %s  last_run=%s\n", run.ID, formatCBTTime(run.LastRun))
	}

	return nil
})

var cbtIntervalsCmd = adapt(&cobra.Command{
	Use:   "intervals <network>",
	Short: "Show interval type definitions mapping positions to human units (always JSON)",
	Args:  cobra.ExactArgs(1),
}, operations.CBTGetIntervalTypes, func(args []string) (operations.CBTNetworkArgs, error) {
	return operations.CBTNetworkArgs{Network: args[0]}, nil
}, func(intervals operations.CBTIntervalTypes) error {
	return printJSON(intervals)
})

var cbtLinkCmd = adapt(&cobra.Command{
	Use:   "link <network> <id>",
	Short: "Print a deep link to a model in the CBT web UI",
	Args:  cobra.ExactArgs(2),
}, operations.CBTLinkModel, func(args []string) (operations.CBTModelArgs, error) {
	return operations.CBTModelArgs{Network: args[0], ID: args[1]}, nil
}, func(link operations.CBTLink) error {
	fmt.Println(link.URL)

	return nil
})

func setIfNotEmpty(args map[string]any, key, value string) {
	if value != "" {
		args[key] = value
	}
}

func formatCBTTime(t *time.Time) string {
	if t == nil {
		return "-"
	}

	return t.UTC().Format(time.RFC3339)
}

func formatCBTRangeTime(start, end int64) string {
	from, okStart := cbtPositionTime(start)
	to, okEnd := cbtPositionTime(end)

	if !okStart || !okEnd {
		return ""
	}

	return fmt.Sprintf("  (%s → %s)", from, to)
}

func cbtPositionTime(position int64) (string, bool) {
	if position < 1_260_000_000 || position > 4_000_000_000 {
		return "", false
	}

	return time.Unix(position, 0).UTC().Format(time.RFC3339), true
}
