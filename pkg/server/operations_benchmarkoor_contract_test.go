package server

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/types"
)

//go:embed testdata/benchmarkoor_openapi.yaml
var benchmarkoorSpecYAML []byte

var benchmarkoorSpecRoutes = []struct {
	operation string
	path      string
	args      map[string]any
	params    []string
	recording string
	result    reflect.Type
}{
	{"benchmarkoor.get_index", "/index/", map[string]any{}, nil,
		"benchmarkoor_index.json", reflect.TypeFor[operations.BenchmarkoorIndex]()},
	{"benchmarkoor.list_runs", "/index/query/runs", map[string]any{"limit": 7, "offset": 3, "select": "run_id,client,status", "order": "timestamp.desc"}, []string{"limit", "offset", "select", "order"},
		"benchmarkoor_runs_selected.json", nil},
	{"benchmarkoor.get_run", "/index/query/runs", map[string]any{"run_id": "1765960000_geth_a1b2c3"}, []string{"limit"},
		"benchmarkoor_run.json", reflect.TypeFor[struct {
			Data   []operations.BenchmarkoorRun `json:"data"`
			Limit  int                          `json:"limit"`
			Offset int                          `json:"offset"`
			Total  *int                         `json:"total"`
		}]()},
	{"benchmarkoor.list_suites", "/index/query/suites", map[string]any{"limit": 7, "offset": 3, "select": "suite_hash,name", "order": "indexed_at.desc"}, []string{"limit", "offset", "select", "order"},
		"benchmarkoor_suites.json", nil},
	{"benchmarkoor.get_suite_stats", "/index/suites/{hash}/stats", map[string]any{"suite_hash": "5f3c1d0a9b8e7f62"}, nil,
		"benchmarkoor_suite_stats.json", reflect.TypeFor[operations.BenchmarkoorSuiteStats]()},
	{"benchmarkoor.query_test_stats", "/index/query/test_stats", map[string]any{"limit": 7, "offset": 3, "select": "client", "order": "client.desc"}, []string{"limit", "offset", "select", "order"},
		"benchmarkoor_test_stats.json", nil},
	{"benchmarkoor.query_block_logs", "/index/query/test_stats_block_logs", map[string]any{"limit": 7, "offset": 3, "select": "client", "order": "client.desc"}, []string{"limit", "offset", "select", "order"},
		"benchmarkoor_block_logs.json", nil},
	{"benchmarkoor.list_live_runs", "/index/live_runs", map[string]any{}, nil,
		"benchmarkoor_live_runs.json", reflect.TypeFor[[]operations.BenchmarkoorLiveRun]()},
	{"benchmarkoor.get_file", "/files/{path}", map[string]any{"path": "file.json"}, nil,
		"benchmarkoor_run.json", nil},
}

// benchmarkoorSpecMemoryDelta is where benchmarkoor's spec and its code
// disagree: the spec names a step's memory change memory_delta, while its
// ResourceTotals sends memory_delta_bytes, as the recordings show. R follows
// the code.
const benchmarkoorSpecMemoryDelta = ".resource_totals.memory_delta is in the spec but not in R"

func loadBenchmarkoorSpec(t *testing.T) *openapi3.T {
	t.Helper()

	loader := openapi3.NewLoader()
	spec, err := loader.LoadFromData(benchmarkoorSpecYAML)
	require.NoError(t, err)

	return spec
}

func TestBenchmarkoorRoutesMatchSpec(t *testing.T) {
	t.Parallel()

	spec := loadBenchmarkoorSpec(t)

	for _, route := range benchmarkoorSpecRoutes {
		t.Run(route.operation+" "+route.path, func(t *testing.T) {
			t.Parallel()

			transport := &recordingTransport{body: string(recorded(t, route.recording)), contentType: "application/json"}
			svc := newBenchmarkoorService(t, transport, types.DatasourceInfo{Name: "test"})
			rec := callBenchmarkoorOp(t, svc, route.operation, route.args)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			renderRecorded(t, route.operation, rec)
			require.NotNil(t, transport.last)
			assert.Equal(t, http.MethodGet, transport.last.Method)
			assert.Equal(t, "/benchmarkoor/api/v1"+strings.NewReplacer("{hash}", "5f3c1d0a9b8e7f62", "{path}", "file.json").Replace(route.path), transport.last.URL.Path)

			item := spec.Paths.Find(route.path)
			if route.operation == operations.BenchmarkoorListLiveRuns.ID || route.operation == operations.BenchmarkoorListSuites.ID {
				require.Nil(t, item, "the vendored spec describes %s now; compare its schema", route.path)

				if route.result != nil {
					requireRecordedFieldsKnown(t, recorded(t, route.recording), route.result)
				}

				return
			}

			require.NotNil(t, item, "path %s missing from the benchmarkoor OpenAPI spec", route.path)

			operation := item.GetOperation(http.MethodGet)
			require.NotNil(t, operation, "path %s has no GET operation in the benchmarkoor OpenAPI spec", route.path)

			declared := make(map[string]bool, len(operation.Parameters))
			for _, ref := range operation.Parameters {
				if ref.Value != nil && ref.Value.In == "query" {
					declared[ref.Value.Name] = true
				}
			}

			for _, param := range route.params {
				want := fmt.Sprint(route.args[param])
				if route.operation == operations.BenchmarkoorGetRun.ID {
					want = "1"
				}

				assert.Equal(t, want, transport.last.URL.Query().Get(param))
				assert.True(t, declared[param],
					"query param %q is not declared on GET %s in the benchmarkoor OpenAPI spec", param, route.path)
			}

			if route.result == nil {
				assert.Equal(t, recorded(t, route.recording), rec.Body.Bytes(), "a query whose select picks the columns passes the answer through")

				return
			}

			response := operation.Responses.Value("200")
			require.NotNil(t, response, "GET %s has no 200 answer in the benchmarkoor OpenAPI spec", route.path)

			for _, mismatch := range schemaMismatches(response.Value.Content.Get("application/json").Schema, route.result, "", false) {
				if !strings.HasSuffix(mismatch, benchmarkoorSpecMemoryDelta) {
					t.Errorf("GET %s: %s", route.path, mismatch)
				}
			}

			requireRecordedFieldsKnown(t, recorded(t, route.recording), route.result)
		})
	}
}

func TestBenchmarkoorEqShorthandColumnsInSpec(t *testing.T) {
	t.Parallel()

	spec := loadBenchmarkoorSpec(t)

	routes := map[string][]string{
		"/index/query/runs":       {"run_id", "client", "status", "suite_hash"},
		"/index/query/test_stats": {"run_id", "client", "test_name", "suite_hash"},
	}

	for path, columns := range routes {
		id := map[string]string{"/index/query/runs": "benchmarkoor.list_runs", "/index/query/test_stats": "benchmarkoor.query_test_stats"}[path]
		transport := &recordingTransport{body: `{"data":[]}`, contentType: "application/json"}
		args := map[string]any{}
		for _, column := range columns {
			args[column] = column + "-value"
		}
		rec := callBenchmarkoorOp(t, newBenchmarkoorService(t, transport, types.DatasourceInfo{Name: "test"}), id, args)
		require.Equal(t, http.StatusOK, rec.Code)
		require.NotNil(t, transport.last)
		assert.Equal(t, "/benchmarkoor/api/v1"+path, transport.last.URL.Path)
		item := spec.Paths.Find(path)
		require.NotNil(t, item, "path %s missing from the benchmarkoor OpenAPI spec", path)

		operation := item.GetOperation(http.MethodGet)
		require.NotNil(t, operation)

		for _, column := range columns {
			assert.Equal(t, "eq."+column+"-value", transport.last.URL.Query().Get(column))
			assert.Contains(t, operation.Description, column,
				"filter column %q is not documented on GET %s", column, path)
		}
	}
}

func TestBenchmarkoorSpecServesAPIV1(t *testing.T) {
	t.Parallel()

	spec := loadBenchmarkoorSpec(t)

	require.NotEmpty(t, spec.Servers)

	for _, server := range spec.Servers {
		assert.True(t, strings.HasSuffix(server.URL, "/api/v1"),
			"benchmarkoor spec server %q is not rooted at /api/v1", server.URL)
	}
}

func TestBenchmarkoorOperationsDecodeTheRecordedAnswers(t *testing.T) {
	t.Parallel()

	execute := func(t *testing.T, id, recording string, args map[string]any) []byte {
		t.Helper()

		transport := &recordingTransport{body: string(recorded(t, recording)), contentType: "application/json"}
		svc := newBenchmarkoorService(t, transport, types.DatasourceInfo{Name: "production"})

		rec := callBenchmarkoorOp(t, svc, id, args)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))

		renderEveryHint(t, id, operations.Media{ContentType: rec.Header().Get("Content-Type"), Header: rec.Header()}, rec.Body.Bytes())

		return rec.Body.Bytes()
	}

	var index operations.BenchmarkoorIndex
	require.NoError(t, json.Unmarshal(execute(t, operations.BenchmarkoorGetIndex.ID, "benchmarkoor_index.json", map[string]any{}), &index))
	require.Len(t, index.Entries, 2)
	assert.Equal(t, "rpc-debug-setHead", index.Entries[0].Instance.RollbackStrategy)
	assert.Equal(t, uint64(3300000000), index.Entries[0].Tests.Steps.Test.GasUsed)
	assert.Equal(t, int64(-1048576), index.Entries[0].Tests.Steps.Setup.ResourceTotals.MemoryDeltaBytes)
	assert.Equal(t, map[string]string{"labels.ci": "github-actions", "labels.trigger": "schedule"}, index.Entries[0].Metadata)
	assert.Equal(t, "container exited with code 137", index.Entries[1].TerminationReason)

	var run operations.BenchmarkoorRun
	require.NoError(t, json.Unmarshal(execute(t, operations.BenchmarkoorGetRun.ID, "benchmarkoor_run.json", map[string]any{"run_id": "1765960000_geth_a1b2c3"}), &run))
	assert.Equal(t, "1765960000_geth_a1b2c3", run.RunID)
	assert.Equal(t, "5f3c1d0a9b8e7f62", run.SuiteHash)
	assert.Equal(t, 11, run.TestsPassed)
	assert.Equal(t, 1, run.TestsFailed)
	require.NotNil(t, run.Steps)

	var stats operations.BenchmarkoorSuiteStats
	require.NoError(t, json.Unmarshal(execute(t, operations.BenchmarkoorGetSuiteStats.ID, "benchmarkoor_suite_stats.json", map[string]any{"suite_hash": "5f3c1d0a9b8e7f62"}), &stats))
	durations := stats["tests/osaka/eip7883_modexp_gas_increase/test_modexp_worst_case.py::test_modexp[fork_Osaka-blockchain_test]"].Durations
	require.Len(t, durations, 2)
	assert.Equal(t, "1765960000_geth_a1b2c3", durations[0].RunID)
	assert.Equal(t, 1, durations[0].Steps.Test.RPCCallsCount)

	live := execute(t, operations.BenchmarkoorListLiveRuns.ID, "benchmarkoor_live_runs.json", map[string]any{})
	assert.JSONEq(t, string(recorded(t, "benchmarkoor_live_runs.json")), string(live), "a live run keeps every recorded field, its config included")
}

func TestBenchmarkoorAnswersThatAreNotTheResultAreRefused(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		id   string
		args map[string]any
		body string
	}{
		"index entry without its run":  {operations.BenchmarkoorGetIndex.ID, map[string]any{}, `{"generated":1,"entries":[{"discovery_path":"x","timestamp":1,"instance":null,"tests":{"tests_total":0,"tests_passed":0,"tests_failed":0,"steps":{}}}]}`},
		"null index":                   {operations.BenchmarkoorGetIndex.ID, map[string]any{}, `null`},
		"live runs as an object":       {operations.BenchmarkoorListLiveRuns.ID, map[string]any{}, `{"data":[]}`},
		"run row of another shape":     {operations.BenchmarkoorGetRun.ID, map[string]any{"run_id": "r"}, `{"data":[{"run_id":"r","client":"geth"}]}`},
		"suite stats of another shape": {operations.BenchmarkoorGetSuiteStats.ID, map[string]any{"suite_hash": "s"}, `{"t":{"runs":[]}}`},
	} {
		transport := &recordingTransport{body: tc.body, contentType: "application/json"}
		svc := newBenchmarkoorService(t, transport, types.DatasourceInfo{Name: "production"})

		rec := callBenchmarkoorOp(t, svc, tc.id, tc.args)
		assert.Equal(t, http.StatusBadGateway, rec.Code, "%s: %s", name, rec.Body.String())
	}

	transport := &recordingTransport{status: http.StatusUnauthorized, body: `{"error":"authentication required"}`, contentType: "application/json"}
	rec := callBenchmarkoorOp(t, newBenchmarkoorService(t, transport, types.DatasourceInfo{Name: "production"}), operations.BenchmarkoorGetIndex.ID, map[string]any{})
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.JSONEq(t, `{"error":"benchmarkoor: authentication required"}`, rec.Body.String())
}
