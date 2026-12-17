package cli

import (
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var (
	promQueryTime     string
	promRangeStart    string
	promRangeEnd      string
	promRangeStep     string
	promLabelStart    string
	promLabelEnd      string
	promLabelContains string
	promLabelLimit    int
)

var prometheusCmd = &cobra.Command{
	GroupID: groupDirect,
	Use:     "prometheus",
	Short:   "Query Prometheus metrics",
	Long: `Query Prometheus for infrastructure metrics.

Prometheus datasource names are deployment-specific. List them before querying.
If you do not know the metric name, discover names through the __name__ label
with --contains and --limit so the output stays small.

Examples:
  panda prometheus list-datasources
  panda prometheus label-values <datasource> __name__ --contains '<term>' --limit 50
  panda prometheus labels <datasource>
  panda prometheus label-values <datasource> job --contains '<term>' --limit 50
  panda prometheus query <datasource> "up"
  panda prometheus query-range <datasource> "rate(http_requests_total[5m])" --start now-1h --end now --step 1m`,
}

func init() {
	rootCmd.AddCommand(prometheusCmd)

	prometheusCmd.AddCommand(promListDatasourcesCmd)
	prometheusCmd.AddCommand(promQueryCmd)
	promQueryCmd.Flags().StringVar(&promQueryTime, "time", "", "Evaluation timestamp (RFC3339, unix, or 'now-1h')")

	prometheusCmd.AddCommand(promQueryRangeCmd)
	promQueryRangeCmd.Flags().StringVar(&promRangeStart, "start", "", "Start time (RFC3339, unix, or 'now-1h'; default 'now-1h')")
	promQueryRangeCmd.Flags().StringVar(&promRangeEnd, "end", "", "End time (RFC3339, unix, or 'now'; default 'now')")
	promQueryRangeCmd.Flags().StringVar(&promRangeStep, "step", "", "Resolution step e.g. '1m' (required)")
	_ = promQueryRangeCmd.MarkFlagRequired("step")

	prometheusCmd.AddCommand(promLabelsCmd)
	promLabelsCmd.Flags().StringVar(&promLabelStart, "start", "", "Start time (RFC3339, unix, or 'now-1h')")
	promLabelsCmd.Flags().StringVar(&promLabelEnd, "end", "", "End time (RFC3339, unix, or 'now')")

	prometheusCmd.AddCommand(promLabelValuesCmd)
	promLabelValuesCmd.Flags().StringVar(&promLabelStart, "start", "", "Start time (RFC3339, unix, or 'now-1h')")
	promLabelValuesCmd.Flags().StringVar(&promLabelEnd, "end", "", "End time (RFC3339, unix, or 'now')")
	promLabelValuesCmd.Flags().StringVar(&promLabelContains, "contains", "", "Case-insensitive substring filter applied before printing")
	promLabelValuesCmd.Flags().IntVar(&promLabelLimit, "limit", 0, "Maximum values to print after filtering (0 = all)")

	promQueryCmd.ValidArgsFunction = completeDatasourceNames("prometheus")
	promQueryRangeCmd.ValidArgsFunction = completeDatasourceNames("prometheus")
	promLabelsCmd.ValidArgsFunction = completeDatasourceNames("prometheus")
	promLabelValuesCmd.ValidArgsFunction = completeDatasourceNames("prometheus")
}

var promListDatasourcesCmd = &cobra.Command{
	Use:   "list-datasources",
	Short: "List available Prometheus datasources",
	RunE: func(cmd *cobra.Command, _ []string) error {
		response, err := runServerOperation(cmd, "prometheus.list_datasources", map[string]any{})
		if err != nil {
			return err
		}

		return printDatasourceList(response)
	},
}

var promQueryCmd = adapt(&cobra.Command{
	Use:   "query <datasource> <promql>",
	Short: "Execute an instant PromQL query",
	Long: `Execute an instant PromQL query.

Datasource names come from 'panda prometheus list-datasources'. Metric names
and labels are deployment-specific; discover metric names with:
  panda prometheus label-values <datasource> __name__ --contains '<term>' --limit 50`,
	Args: cobra.ExactArgs(2),
}, operations.PrometheusQuery, func(args []string) (operations.PrometheusQueryArgs, error) {
	return operations.PrometheusQueryArgs{Datasource: args[0], Query: args[1], Time: promQueryTime}, nil
}, printPromResult)

var promQueryRangeCmd = adapt(&cobra.Command{
	Use:   "query-range <datasource> <promql>",
	Short: "Execute a range PromQL query",
	Args:  cobra.ExactArgs(2),
}, operations.PrometheusQueryRange, func(args []string) (operations.PrometheusQueryRangeArgs, error) {
	return operations.PrometheusQueryRangeArgs{
		Datasource: args[0], Query: args[1], Start: promRangeStart, End: promRangeEnd, Step: promRangeStep,
	}, nil
}, printPromResult)

var promLabelsCmd = adapt(&cobra.Command{
	Use:   "labels <datasource>",
	Short: "List all label names",
	Long: `List all label names for a Prometheus datasource.

Datasource names come from 'panda prometheus list-datasources'.`,
	Args: cobra.ExactArgs(1),
}, operations.PrometheusGetLabels, func(args []string) (operations.PrometheusGetLabelsArgs, error) {
	return operations.PrometheusGetLabelsArgs{Datasource: args[0], Start: promLabelStart, End: promLabelEnd}, nil
}, func(labels operations.PrometheusLabels) error {
	return printPromLabels(labels, "", 0)
})

var promLabelValuesCmd = adapt(&cobra.Command{
	Use:   "label-values <datasource> <label>",
	Short: "Get all values for a label",
	Long: `Get all values for a Prometheus label.

Use label '__name__' to discover metric names. Use --contains and --limit for
broad labels, then query a metric after checking labels with
'panda prometheus labels <datasource>'.`,
	Args: cobra.ExactArgs(2),
}, operations.PrometheusGetLabelValues, func(args []string) (operations.PrometheusGetLabelValuesArgs, error) {
	return operations.PrometheusGetLabelValuesArgs{Datasource: args[0], Label: args[1], Start: promLabelStart, End: promLabelEnd}, nil
}, func(values operations.PrometheusLabels) error {
	return printPromLabels(values, promLabelContains, promLabelLimit)
})

func printPromAnnotations(warnings, infos []string) {
	for _, warning := range warnings {
		fmt.Fprintln(os.Stderr, "warning:", warning)
	}

	for _, info := range infos {
		fmt.Fprintln(os.Stderr, "info:", info)
	}
}

func printPromLabels(labels operations.PrometheusLabels, contains string, limit int) error {
	printPromAnnotations(labels.Warnings, labels.Infos)

	needle := strings.ToLower(strings.TrimSpace(contains))
	printed := 0

	for _, value := range labels.Data {
		if limit > 0 && printed >= limit {
			break
		}

		if needle != "" && !strings.Contains(strings.ToLower(value), needle) {
			continue
		}

		fmt.Println(value)
		printed++
	}

	return nil
}

func printPromResult(result operations.PrometheusQueryResult) error {
	printPromAnnotations(result.Warnings, result.Infos)

	data := result.Data

	switch data.ResultType {
	case operations.PrometheusVector:
		for _, sample := range data.Vector {
			value := ""
			if sample.Value != nil {
				value = sample.Value.Value
			} else {
				value = formatPromHistogram(sample.Histogram.Histogram)
			}

			fmt.Printf("%s => %s\n", formatLabelSet(sample.Metric), value)
		}
	case operations.PrometheusMatrix:
		for _, series := range data.Matrix {
			fmt.Printf("%s:\n", formatLabelSet(series.Metric))

			for _, point := range series.Values {
				fmt.Printf("  %s => %s\n", formatPromTime(point.Time), point.Value)
			}

			for _, point := range series.Histograms {
				fmt.Printf("  %s => %s\n", formatPromTime(point.Time), formatPromHistogram(point.Histogram))
			}
		}
	case operations.PrometheusScalar:
		fmt.Println(data.Scalar.Value)
	case operations.PrometheusString:
		fmt.Println(data.String.Value)
	}

	return nil
}

func formatPromTime(seconds float64) string {
	return time.UnixMilli(int64(math.Round(seconds * 1000))).UTC().Format(time.RFC3339Nano)
}

func formatPromHistogram(h operations.PrometheusHistogram) string {
	return fmt.Sprintf("histogram count=%s sum=%s buckets=%d", h.Count, h.Sum, len(h.Buckets))
}
