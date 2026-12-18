package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

const benchmarkoorRunsJSON = `{"data":[{"run_id":"1765960000_geth_a1b2c3","timestamp":1765960000,"client":"geth","status":"completed","tests_passed":11,"tests_total":12}],"limit":100,"offset":0}`

func resetBenchmarkoorFlags() {
	benchmarkoorDatasource, benchmarkoorClient, benchmarkoorStatus, benchmarkoorSuite = "", "", "", ""
	benchmarkoorRunID, benchmarkoorTestName, benchmarkoorOrder, benchmarkoorSelect = "", "", "", ""
	benchmarkoorFilters = nil
	benchmarkoorLimit, benchmarkoorOffset, benchmarkoorMaxRuns = 0, 0, 0
	benchmarkoorLinkIsSuite = false
}

func TestBenchmarkoorCommandsCallTheirOperations(t *testing.T) {
	t.Cleanup(resetBenchmarkoorFlags)

	calls := operationServer(t, map[string]operationAnswer{
		operations.BenchmarkoorListRuns.ID:  {contentType: "application/json", body: benchmarkoorRunsJSON},
		operations.BenchmarkoorLinkRun.ID:   {contentType: "application/json", body: `{"url":"https://benchmarkoor.example/runs/r1","datasource":"production"}`},
		operations.BenchmarkoorLinkSuite.ID: {contentType: "application/json", body: `{"url":"https://benchmarkoor.example/suites/s1","datasource":"production"}`},
		operations.BenchmarkoorGetFile.ID:   {contentType: "text/plain", body: "line 1\nline 2\n"},
		operations.BenchmarkoorGetIndex.ID: {contentType: "application/json", body: `{"generated":1797540387,"entries":[{"discovery_path":"repricings/results","run_id":"1765960000_geth_a1b2c3",` +
			`"timestamp":1765960000,"instance":{"id":"geth","client":"geth","image":"ethpandaops/geth:performance"},` +
			`"tests":{"tests_total":12,"tests_passed":11,"tests_failed":1,"steps":{}},"status":"completed"}]}`},
		operations.BenchmarkoorListLiveRuns.ID: {contentType: "application/json", body: `[{"id":2,"discovery_path":"repricings/results","run_id":"r2","timestamp":1765960000,"status":"running","client":"nethermind",` +
			`"tests_passed":5,"tests_failed":0,"tests_total":12,"last_reported_at":"2026-12-17T20:46:27Z"}]`},
	})

	for _, tc := range []struct {
		args []string
		want recordedOperation
		out  string
	}{
		{
			[]string{"benchmarkoor", "runs", "--client", "geth", "--limit", "10", "--filter", "tests_failed=gt.0", "--datasource", "production"},
			recordedOperation{id: "benchmarkoor.list_runs", args: map[string]any{
				"datasource": "production", "client": "geth", "limit": float64(10), "filters": map[string]any{"tests_failed": "gt.0"},
			}},
			"  1765960000_geth_a1b2c3  2025-12-17T08:26:40Z  geth         completed  passed=11/12\n",
		},
		{
			[]string{"benchmarkoor", "link", "r1", "--suite=false"},
			recordedOperation{id: "benchmarkoor.link_run", args: map[string]any{"run_id": "r1"}},
			"https://benchmarkoor.example/runs/r1\n",
		},
		{
			[]string{"benchmarkoor", "link", "s1", "--suite=true"},
			recordedOperation{id: "benchmarkoor.link_suite", args: map[string]any{"suite_hash": "s1"}},
			"https://benchmarkoor.example/suites/s1\n",
		},
		{
			[]string{"benchmarkoor", "file", "repricings/results/runs/r1/output.log", "--datasource", "production"},
			recordedOperation{id: "benchmarkoor.get_file", args: map[string]any{"datasource": "production", "path": "repricings/results/runs/r1/output.log"}},
			"line 1\nline 2\n",
		},
		{
			[]string{"benchmarkoor", "index"},
			recordedOperation{id: "benchmarkoor.get_index", args: map[string]any{}},
			"  1765960000_geth_a1b2c3  2025-12-17T08:26:40Z  geth         completed  passed=11/12  repricings/results\n",
		},
		{
			[]string{"benchmarkoor", "live"},
			recordedOperation{id: "benchmarkoor.list_live_runs", args: map[string]any{}},
			"  r2  nethermind   5/12 passed  last_report=2026-12-17T20:46:27Z\n",
		},
	} {
		*calls = nil
		resetBenchmarkoorFlags()

		out, err := runCommand(t, "text", tc.args...)
		require.NoError(t, err, tc.args)
		assert.Equal(t, []recordedOperation{tc.want}, *calls, tc.args)
		assert.Equal(t, tc.out, out, tc.args)
	}

	resetBenchmarkoorFlags()

	out, err := runCommand(t, "json", "benchmarkoor", "runs")
	require.NoError(t, err)
	assert.JSONEq(t, benchmarkoorRunsJSON, out, "--json prints benchmarkoor's answer")

	*calls = nil

	_, err = runCommand(t, "text", "benchmarkoor", "runs", "--filter", "tests_failed")
	assert.Error(t, err)
	assert.Empty(t, *calls, "a malformed --filter never reaches the server")
}
