package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var benchmarkoorCmd = &cobra.Command{
	GroupID: groupDirect,
	Use:     "benchmarkoor",
	Short:   "Query execution-client benchmark results: runs, suites, throughput",
	Long: `Query benchmarkoor, the execution-client benchmarking service. Runs replay
standardized test fixtures against EL clients (geth, reth, nethermind, besu,
erigon, ...) and record gas throughput (MGas/s), per-test wall time, system
resources, and per-block EL timing internals.

Runs of the same test set share a suite hash; use 'suite-stats' to compare
clients on identical workloads. Query commands accept PostgREST-style
--filter flags (column=operator.value) and --order (column.asc|desc).

The --datasource flag can be omitted when a single benchmarkoor datasource is
configured.

Examples:
  panda benchmarkoor datasources
  panda benchmarkoor index
  panda benchmarkoor runs --client geth --limit 10
  panda benchmarkoor runs --filter tests_failed=gt.0
  panda benchmarkoor run <run_id>
  panda benchmarkoor suites
  panda benchmarkoor suite-stats <suite_hash>
  panda benchmarkoor tests --run <run_id> --order test_mgas_s.desc
  panda benchmarkoor block-logs --run <run_id> --order timing_total_ms.desc
  panda benchmarkoor live
  panda benchmarkoor file <discovery_path>/runs/<run_id>/result.json
  panda benchmarkoor link <run_id>`,
}

var (
	benchmarkoorDatasource  string
	benchmarkoorClient      string
	benchmarkoorStatus      string
	benchmarkoorSuite       string
	benchmarkoorRunID       string
	benchmarkoorTestName    string
	benchmarkoorFilters     []string
	benchmarkoorOrder       string
	benchmarkoorSelect      string
	benchmarkoorLimit       uint64
	benchmarkoorOffset      uint64
	benchmarkoorMaxRuns     uint64
	benchmarkoorLinkIsSuite bool
)

func init() {
	rootCmd.AddCommand(benchmarkoorCmd)

	benchmarkoorCmd.AddCommand(
		benchmarkoorDatasourcesCmd,
		benchmarkoorIndexCmd,
		benchmarkoorRunsCmd,
		benchmarkoorRunCmd,
		benchmarkoorSuitesCmd,
		benchmarkoorSuiteStatsCmd,
		benchmarkoorTestsCmd,
		benchmarkoorBlockLogsCmd,
		benchmarkoorLiveCmd,
		benchmarkoorFileCmd,
		benchmarkoorLinkCmd,
	)

	for _, cmd := range []*cobra.Command{
		benchmarkoorIndexCmd,
		benchmarkoorRunsCmd,
		benchmarkoorRunCmd,
		benchmarkoorSuitesCmd,
		benchmarkoorSuiteStatsCmd,
		benchmarkoorTestsCmd,
		benchmarkoorBlockLogsCmd,
		benchmarkoorLiveCmd,
		benchmarkoorFileCmd,
		benchmarkoorLinkCmd,
	} {
		cmd.Flags().StringVar(&benchmarkoorDatasource, "datasource", "",
			"Benchmarkoor datasource name (optional when only one is configured)")
		_ = cmd.RegisterFlagCompletionFunc("datasource", func(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return completeDatasourceNames("benchmarkoor")(cmd, nil, toComplete)
		})
	}

	for _, cmd := range []*cobra.Command{
		benchmarkoorRunsCmd,
		benchmarkoorSuitesCmd,
		benchmarkoorTestsCmd,
		benchmarkoorBlockLogsCmd,
	} {
		cmd.Flags().StringArrayVar(&benchmarkoorFilters, "filter", nil,
			"PostgREST filter, column=operator.value (e.g. tests_failed=gt.0); repeatable")
		cmd.Flags().StringVar(&benchmarkoorOrder, "order", "", "Sort directives (e.g. timestamp.desc)")
		cmd.Flags().Uint64Var(&benchmarkoorLimit, "limit", 0, "Maximum rows to return")
		cmd.Flags().Uint64Var(&benchmarkoorOffset, "offset", 0, "Rows to skip")
	}

	benchmarkoorRunsCmd.Flags().StringVar(&benchmarkoorClient, "client", "", "Filter by execution client")
	benchmarkoorRunsCmd.Flags().StringVar(&benchmarkoorStatus, "status", "",
		"Filter by status (running, completed, failed, container_died, cancelled, timeout)")
	benchmarkoorRunsCmd.Flags().StringVar(&benchmarkoorSuite, "suite", "", "Filter by suite hash")

	benchmarkoorSuiteStatsCmd.Flags().Uint64Var(&benchmarkoorMaxRuns, "max-runs-per-client", 0,
		"Cap recent runs per client included in the stats (1-200; benchmarkoor defaults to 30)")

	for _, cmd := range []*cobra.Command{benchmarkoorTestsCmd, benchmarkoorBlockLogsCmd} {
		cmd.Flags().StringVar(&benchmarkoorRunID, "run", "", "Filter by run ID")
		cmd.Flags().StringVar(&benchmarkoorClient, "client", "", "Filter by execution client")
		cmd.Flags().StringVar(&benchmarkoorTestName, "test", "", "Filter by test name")
		cmd.Flags().StringVar(&benchmarkoorSelect, "select", "", "Comma-separated columns to return")
	}

	benchmarkoorTestsCmd.Flags().StringVar(&benchmarkoorSuite, "suite", "", "Filter by suite hash")

	benchmarkoorLinkCmd.Flags().BoolVar(&benchmarkoorLinkIsSuite, "suite", false,
		"Treat the ID as a suite hash and link to the suite page")

	covers(benchmarkoorLinkCmd, operations.BenchmarkoorLinkRun.Definition, operations.BenchmarkoorLinkSuite.Definition)
}

var benchmarkoorDatasourcesCmd = &cobra.Command{
	Use:   "datasources",
	Short: "List benchmarkoor datasources",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		response, err := runServerOperation(cmd, "benchmarkoor.list_datasources", map[string]any{})
		if err != nil {
			return err
		}

		return printListing(response, "datasources", "No benchmarkoor datasources found.")
	},
}

var benchmarkoorIndexCmd = adapt(&cobra.Command{
	Use:   "index",
	Short: "List every indexed benchmark run across discovery paths, newest first",
	Args:  cobra.NoArgs,
}, operations.BenchmarkoorGetIndex, func([]string) (operations.BenchmarkoorDatasourceArgs, error) {
	return operations.BenchmarkoorDatasourceArgs{Datasource: benchmarkoorDatasource}, nil
}, func(index operations.BenchmarkoorIndex) error {
	if len(index.Entries) == 0 {
		fmt.Println("No benchmark runs indexed.")

		return nil
	}

	for _, entry := range index.Entries {
		client := "-"
		if entry.Instance != nil {
			client = entry.Instance.Client
		}

		fmt.Printf("  %s  %s  %-12s %-10s passed=%d/%d  %s\n",
			entry.RunID, benchmarkoorTimestamp(float64(entry.Timestamp)), client, entry.Status,
			entry.Tests.Passed, entry.Tests.Total, entry.DiscoveryPath)
	}

	return nil
})

var benchmarkoorRunsCmd = adapt(&cobra.Command{
	Use:   "runs",
	Short: "List indexed benchmark runs",
	Args:  cobra.NoArgs,
}, operations.BenchmarkoorListRuns, func([]string) (operations.BenchmarkoorListRunsArgs, error) {
	filters, err := benchmarkoorFilterFlags()

	return operations.BenchmarkoorListRunsArgs{
		Datasource: benchmarkoorDatasource, Limit: benchmarkoorLimit, Offset: benchmarkoorOffset, Order: benchmarkoorOrder, Filters: filters,
		Client: benchmarkoorClient, Status: benchmarkoorStatus, SuiteHash: benchmarkoorSuite,
	}, err
}, renderBenchmarkoorRows("No benchmark runs found.", func(run map[string]any) {
	fmt.Printf("  %v  %s  %-12v %-10v passed=%v/%v\n",
		run["run_id"],
		benchmarkoorTimestamp(run["timestamp"]),
		run["client"],
		run["status"],
		formatJSONNumber(run["tests_passed"]),
		formatJSONNumber(run["tests_total"]),
	)
}))

var benchmarkoorRunCmd = adapt(&cobra.Command{
	Use:   "run <run_id>",
	Short: "Get one benchmark run with per-step stats (always JSON)",
	Args:  cobra.ExactArgs(1),
}, operations.BenchmarkoorGetRun, func(args []string) (operations.BenchmarkoorRunArgs, error) {
	return operations.BenchmarkoorRunArgs{Datasource: benchmarkoorDatasource, RunID: args[0]}, nil
}, func(run operations.BenchmarkoorRun) error {
	return printJSON(run)
})

var benchmarkoorSuitesCmd = adapt(&cobra.Command{
	Use:   "suites",
	Short: "List indexed test suites",
	Args:  cobra.NoArgs,
}, operations.BenchmarkoorListSuites, func([]string) (operations.BenchmarkoorListSuitesArgs, error) {
	filters, err := benchmarkoorFilterFlags()

	return operations.BenchmarkoorListSuitesArgs{
		Datasource: benchmarkoorDatasource, Limit: benchmarkoorLimit, Offset: benchmarkoorOffset, Order: benchmarkoorOrder, Filters: filters,
	}, err
}, renderBenchmarkoorRows("No suites found.", func(suite map[string]any) {
	fmt.Printf("  %v  %v  tests=%v\n", suite["suite_hash"], suite["name"], formatJSONNumber(suite["tests_total"]))
}))

var benchmarkoorSuiteStatsCmd = adapt(&cobra.Command{
	Use:   "suite-stats <suite_hash>",
	Short: "Per-test duration/gas history for a suite across clients (always JSON)",
	Args:  cobra.ExactArgs(1),
}, operations.BenchmarkoorGetSuiteStats, func(args []string) (operations.BenchmarkoorSuiteStatsArgs, error) {
	return operations.BenchmarkoorSuiteStatsArgs{Datasource: benchmarkoorDatasource, SuiteHash: args[0], MaxRunsPerClient: benchmarkoorMaxRuns}, nil
}, func(stats operations.BenchmarkoorSuiteStats) error {
	return printJSON(stats)
})

var benchmarkoorTestsCmd = adapt(&cobra.Command{
	Use:   "tests",
	Short: "Query per-test stats: gas used, wall time, MGas/s, resources",
	Args:  cobra.NoArgs,
}, operations.BenchmarkoorQueryTestStats, func([]string) (operations.BenchmarkoorTestStatsArgs, error) {
	return benchmarkoorTestStatsArgs(benchmarkoorSuite)
}, renderBenchmarkoorRows("No test stats found.", func(stat map[string]any) {
	fmt.Printf("  %v  %-12v %v  %v MGas/s\n",
		stat["test_name"], stat["client"], stat["run_id"], formatJSONNumber(stat["test_mgas_s"]))
}))

var benchmarkoorBlockLogsCmd = adapt(&cobra.Command{
	Use:   "block-logs",
	Short: "Query per-block EL timing: execution/state/commit ms, throughput",
	Args:  cobra.NoArgs,
}, operations.BenchmarkoorQueryBlockLogs, func([]string) (operations.BenchmarkoorTestStatsArgs, error) {
	return benchmarkoorTestStatsArgs("")
}, renderBenchmarkoorRows("No block logs found.", func(row map[string]any) {
	fmt.Printf("  block=%v  %-12v total=%vms exec=%vms  %v MGas/s\n",
		formatJSONNumber(row["block_number"]),
		row["client"],
		formatJSONNumber(row["timing_total_ms"]),
		formatJSONNumber(row["timing_execution_ms"]),
		formatJSONNumber(row["throughput_mgas_per_sec"]),
	)
}))

var benchmarkoorLiveCmd = adapt(&cobra.Command{
	Use:   "live",
	Short: "List currently-running benchmark runs",
	Args:  cobra.NoArgs,
}, operations.BenchmarkoorListLiveRuns, func([]string) (operations.BenchmarkoorDatasourceArgs, error) {
	return operations.BenchmarkoorDatasourceArgs{Datasource: benchmarkoorDatasource}, nil
}, func(runs []operations.BenchmarkoorLiveRun) error {
	if len(runs) == 0 {
		fmt.Println("No benchmark runs currently executing.")

		return nil
	}

	for _, run := range runs {
		fmt.Printf("  %s  %-12s %d/%d passed  last_report=%s\n",
			run.RunID, run.Client, run.TestsPassed, run.TestsTotal, run.LastReportedAt)
	}

	return nil
})

var benchmarkoorFileCmd = adapt(&cobra.Command{
	Use:   "file <path>",
	Short: "Fetch a stored result file (e.g. <discovery_path>/runs/<run_id>/result.json)",
	Args:  cobra.ExactArgs(1),
}, operations.BenchmarkoorGetFile, func(args []string) (operations.BenchmarkoorFileArgs, error) {
	return operations.BenchmarkoorFileArgs{Datasource: benchmarkoorDatasource, Path: args[0]}, nil
}, writeMedia)

var benchmarkoorLinkCmd = &cobra.Command{
	Use:   "link <run_id | suite_hash>",
	Short: "Print a deep link to a run (or, with --suite, a suite) in the web UI",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		var (
			res result[operations.BenchmarkoorLink]
			err error
		)

		if benchmarkoorLinkIsSuite {
			res, err = call(commandContext(cmd), operations.BenchmarkoorLinkSuite, operations.BenchmarkoorSuiteArgs{Datasource: benchmarkoorDatasource, SuiteHash: args[0]})
		} else {
			res, err = call(commandContext(cmd), operations.BenchmarkoorLinkRun, operations.BenchmarkoorRunArgs{Datasource: benchmarkoorDatasource, RunID: args[0]})
		}

		if err != nil {
			return err
		}

		return present(res, func(link operations.BenchmarkoorLink) error {
			fmt.Println(link.URL)

			return nil
		})
	},
}

func benchmarkoorTestStatsArgs(suiteHash string) (operations.BenchmarkoorTestStatsArgs, error) {
	filters, err := benchmarkoorFilterFlags()

	return operations.BenchmarkoorTestStatsArgs{
		Datasource: benchmarkoorDatasource, Limit: benchmarkoorLimit, Offset: benchmarkoorOffset, Select: benchmarkoorSelect, Order: benchmarkoorOrder,
		Filters: filters, RunID: benchmarkoorRunID, Client: benchmarkoorClient, TestName: benchmarkoorTestName, SuiteHash: suiteHash,
	}, err
}

func benchmarkoorFilterFlags() (map[string]string, error) {
	if len(benchmarkoorFilters) == 0 {
		return nil, nil
	}

	filters := make(map[string]string, len(benchmarkoorFilters))

	for _, raw := range benchmarkoorFilters {
		column, value, ok := cutFilterFlag(raw)
		if !ok {
			return nil, fmt.Errorf("invalid --filter %q: expected column=operator.value (e.g. tests_failed=gt.0)", raw)
		}

		filters[column] = value
	}

	return filters, nil
}

func renderBenchmarkoorRows(empty string, line func(map[string]any)) func(operations.Media) error {
	return func(media operations.Media) error {
		data, err := io.ReadAll(media.Body)
		if err != nil {
			return err
		}

		if isJSON() {
			return printJSONBytes(data)
		}

		var body struct {
			Data []map[string]any `json:"data"`
		}

		if err := json.Unmarshal(data, &body); err != nil {
			return fmt.Errorf("decoding benchmarkoor response: %w", err)
		}

		if len(body.Data) == 0 {
			fmt.Println(empty)

			return nil
		}

		for _, row := range body.Data {
			line(row)
		}

		return nil
	}
}

func cutFilterFlag(raw string) (string, string, bool) {
	for i := 0; i < len(raw); i++ {
		if raw[i] == '=' {
			if i == 0 || i == len(raw)-1 {
				return "", "", false
			}

			return raw[:i], raw[i+1:], true
		}
	}

	return "", "", false
}

func benchmarkoorTimestamp(value any) string {
	number, ok := value.(float64)
	if !ok || number <= 0 {
		return "-"
	}

	return time.Unix(int64(number), 0).UTC().Format(time.RFC3339)
}
