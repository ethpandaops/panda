package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

const (
	promVectorJSON = `{"data":{"resultType":"vector","result":[` +
		`{"metric":{"__name__":"up","job":"prometheus"},"value":[1797540240,"1"]},` +
		`{"metric":{"handler":"/api/v1/query"},"histogram":[1797540240,{"count":"6","sum":"0.0021","buckets":[[0,"0.0001","0.0002","6"]]}]}]},` +
		`"warnings":["PromQL warning: quantile value should be between 0 and 1"]}`
	promMatrixJSON = `{"data":{"resultType":"matrix","result":[` +
		`{"metric":{"__name__":"up"},"values":[[1797540232,"1"],[1797540236.5,"0"]]}]}}`
	promScalarJSON = `{"data":{"resultType":"scalar","result":[1797540240,"1.5"]}}`
	promLabelsJSON = `{"data":["go_gc_duration_seconds","go_goroutines","process_cpu_seconds_total","up"]}`
)

func resetPrometheusFlags(t *testing.T) {
	t.Helper()

	t.Cleanup(func() {
		promQueryTime, promRangeStart, promRangeEnd, promRangeStep = "", "", "", ""
		promLabelStart, promLabelEnd, promLabelContains, promLabelLimit = "", "", "", 0
	})
}

func TestPrometheusCommandsCallTheirOperations(t *testing.T) {
	resetPrometheusFlags(t)

	calls := operationServer(t, map[string]operationAnswer{
		operations.PrometheusQuery.ID:          {contentType: "application/json", body: promVectorJSON},
		operations.PrometheusQueryRange.ID:     {contentType: "application/json", body: promMatrixJSON},
		operations.PrometheusGetLabels.ID:      {contentType: "application/json", body: promLabelsJSON},
		operations.PrometheusGetLabelValues.ID: {contentType: "application/json", body: promLabelsJSON},
	})

	for _, tc := range []struct {
		args []string
		want recordedOperation
	}{
		{[]string{"prometheus", "query", "metrics", "up"}, recordedOperation{"prometheus.query", map[string]any{"datasource": "metrics", "query": "up"}}},
		{[]string{"prometheus", "query", "metrics", "up", "--time", "now-5m"}, recordedOperation{"prometheus.query", map[string]any{"datasource": "metrics", "query": "up", "time": "now-5m"}}},
		{[]string{"prometheus", "query-range", "metrics", "up", "--step", "1m"}, recordedOperation{"prometheus.query_range", map[string]any{"datasource": "metrics", "query": "up", "step": "1m"}}},
		{
			[]string{"prometheus", "query-range", "metrics", "up", "--start", "now-2h", "--end", "now-1h", "--step", "5m"},
			recordedOperation{"prometheus.query_range", map[string]any{"datasource": "metrics", "query": "up", "start": "now-2h", "end": "now-1h", "step": "5m"}},
		},
		{[]string{"prometheus", "labels", "metrics"}, recordedOperation{"prometheus.get_labels", map[string]any{"datasource": "metrics"}}},
		{[]string{"prometheus", "label-values", "metrics", "__name__", "--start", "now-1h"}, recordedOperation{"prometheus.get_label_values", map[string]any{"datasource": "metrics", "label": "__name__", "start": "now-1h"}}},
	} {
		*calls = nil
		promQueryTime, promRangeStart, promRangeEnd, promLabelStart = "", "", "", ""

		_, err := runCommand(t, "text", tc.args...)
		require.NoError(t, err, tc.args)
		assert.Equal(t, []recordedOperation{tc.want}, *calls, "%v sends only the arguments it was given", tc.args)
	}
}

func TestPrometheusQueryRendersEachResultType(t *testing.T) {
	resetPrometheusFlags(t)

	for _, tc := range []struct {
		answer string
		args   []string
		want   string
	}{
		{promVectorJSON, []string{"query", "metrics", "up"},
			"{__name__=\"up\", job=\"prometheus\"} => 1\n{handler=\"/api/v1/query\"} => histogram count=6 sum=0.0021 buckets=1\n"},
		{promMatrixJSON, []string{"query-range", "metrics", "up", "--step", "4s"},
			"{__name__=\"up\"}:\n  2026-12-17T20:43:52Z => 1\n  2026-12-17T20:43:56.5Z => 0\n"},
		{promScalarJSON, []string{"query", "metrics", "scalar(up) * 1.5"}, "1.5\n"},
	} {
		operationServer(t, map[string]operationAnswer{
			operations.PrometheusQuery.ID:      {contentType: "application/json", body: tc.answer},
			operations.PrometheusQueryRange.ID: {contentType: "application/json", body: tc.answer},
		})

		out, err := runCommand(t, "text", append([]string{"prometheus"}, tc.args...)...)
		require.NoError(t, err, tc.args)
		assert.Equal(t, tc.want, out, tc.args)

		out, err = runCommand(t, "json", append([]string{"prometheus"}, tc.args...)...)
		require.NoError(t, err, tc.args)
		assert.JSONEq(t, tc.answer, out, "--json prints the operation's result")
	}
}

func TestPrometheusLabelValuesFiltersBeforePrinting(t *testing.T) {
	resetPrometheusFlags(t)

	operationServer(t, map[string]operationAnswer{
		operations.PrometheusGetLabelValues.ID: {contentType: "application/json", body: promLabelsJSON},
		operations.PrometheusGetLabels.ID:      {contentType: "application/json", body: promLabelsJSON},
	})

	out, err := runCommand(t, "text", "prometheus", "labels", "metrics")
	require.NoError(t, err)
	assert.Equal(t, "go_gc_duration_seconds\ngo_goroutines\nprocess_cpu_seconds_total\nup\n", out)

	out, err = runCommand(t, "text", "prometheus", "label-values", "metrics", "__name__", "--contains", "GO_", "--limit", "1")
	require.NoError(t, err)
	assert.Equal(t, "go_gc_duration_seconds\n", out)

	promLabelLimit = 0
	out, err = runCommand(t, "text", "prometheus", "label-values", "metrics", "__name__", "--contains", "seconds")
	require.NoError(t, err)
	assert.Equal(t, "go_gc_duration_seconds\nprocess_cpu_seconds_total\n", out)
}
