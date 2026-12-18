package server

import (
	_ "embed"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/types"
)

//go:embed testdata/benchmarkoor_openapi.yaml
var benchmarkoorSpecYAML []byte

var benchmarkoorSpecRoutes = []struct {
	operation string
	path      string
	params    []string
}{
	{"benchmarkoor.get_index", "/index/", nil},
	{"benchmarkoor.list_runs", "/index/query/runs", []string{"limit", "offset", "select", "order"}},
	{"benchmarkoor.get_run", "/index/query/runs", []string{"limit"}},
	{"benchmarkoor.get_suite_stats", "/index/suites/{hash}/stats", nil},
	{"benchmarkoor.query_test_stats", "/index/query/test_stats", []string{"limit", "offset", "select", "order"}},
	{"benchmarkoor.query_block_logs", "/index/query/test_stats_block_logs", []string{"limit", "offset", "select", "order"}},
	{"benchmarkoor.get_file", "/files/{path}", nil},
}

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

			transport := &recordingTransport{body: `{"data":[{"run_id":"abc"}]}`, contentType: "application/json"}
			svc := newBenchmarkoorService(t, transport, types.DatasourceInfo{Name: "test"})
			args := map[string]any{"path": "file.json", "limit": 7, "offset": 3, "select": "client", "order": "client.desc"}
			if route.operation == "benchmarkoor.get_run" {
				args["run_id"] = "abc"
				args["limit"] = 1
			}
			if route.operation == "benchmarkoor.get_suite_stats" {
				args["suite_hash"] = "deadbeef"
			}
			rec := callBenchmarkoorOp(t, svc, route.operation, args)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.NotNil(t, transport.last)
			assert.Equal(t, http.MethodGet, transport.last.Method)
			assert.Equal(t, "/benchmarkoor/api/v1"+strings.NewReplacer("{hash}", "deadbeef", "{path}", "file.json").Replace(route.path), transport.last.URL.Path)

			item := spec.Paths.Find(route.path)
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
				assert.Equal(t, fmt.Sprint(args[param]), transport.last.URL.Query().Get(param))
				assert.True(t, declared[param],
					"query param %q is not declared on GET %s in the benchmarkoor OpenAPI spec", param, route.path)
			}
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
