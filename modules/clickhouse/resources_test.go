package clickhouse

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/types"
)

func TestTableURISegments(t *testing.T) {
	tests := []struct {
		name string
		uri  string
		want []string
	}{
		{name: "cluster", uri: "clickhouse://tables/clickhouse-raw", want: []string{"clickhouse-raw"}},
		{name: "cluster with query", uri: "clickhouse://tables/clickhouse-raw?include=tables", want: []string{"clickhouse-raw"}},
		{name: "cluster and database", uri: "clickhouse://tables/clickhouse-raw/mainnet", want: []string{"clickhouse-raw", "mainnet"}},
		{name: "fully qualified", uri: "clickhouse://tables/clickhouse-raw/mainnet/fct_block_head", want: []string{"clickhouse-raw", "mainnet", "fct_block_head"}},
		{name: "clickhouse-refined cluster", uri: "clickhouse://tables/clickhouse-refined/mainnet/int_block", want: []string{"clickhouse-refined", "mainnet", "int_block"}},
		{name: "trailing slash invalid", uri: "clickhouse://tables/clickhouse-raw/", want: nil},
		{name: "leading slash invalid", uri: "clickhouse://tables//mainnet", want: nil},
		{name: "empty after prefix invalid", uri: "clickhouse://tables/", want: nil},
		{name: "missing prefix", uri: "clickhouse://something/db/table", want: nil},
		{name: "empty", uri: "", want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tableURISegments(tt.uri))
		})
	}
}

func TestTableKey(t *testing.T) {
	assert.Equal(t, "logs_internal.logs", tableKey("logs_internal", "logs"))
	assert.Equal(t, "default.events", tableKey("default", "events"))
}

type recordedQuery struct {
	datasource string
	sql        string
	params     url.Values
}

// fakeCaller answers each query with respond(sql) and records every query.
type fakeCaller struct {
	datasources []types.DatasourceInfo
	respond     func(sql string) string
	queries     []recordedQuery
}

func (f *fakeCaller) caller() module.Caller {
	return module.Caller{
		Datasources: func(context.Context) ([]types.DatasourceInfo, error) {
			return f.datasources, nil
		},
		ClickHouseQuery: func(_ context.Context, datasource, sql string, params url.Values) ([]byte, error) {
			f.queries = append(f.queries, recordedQuery{datasource: datasource, sql: sql, params: params})

			return []byte(f.respond(sql)), nil
		},
	}
}

func (f *fakeCaller) sqls() []string {
	out := make([]string, 0, len(f.queries))
	for _, q := range f.queries {
		out = append(out, q.sql)
	}

	return out
}

type templateRegistry struct {
	templates []types.TemplateResource
}

func (r *templateRegistry) RegisterStatic(types.StaticResource) {}

func (r *templateRegistry) RegisterTemplate(res types.TemplateResource) {
	r.templates = append(r.templates, res)
}

// schemaResources registers the module's resources with caller set and
// returns a reader that dispatches a URI to the matching resource handler.
func schemaResources(t *testing.T, caller *fakeCaller) func(uri string) (string, error) {
	t.Helper()

	m := New()
	m.SetCaller(caller.caller())

	reg := &templateRegistry{}
	require.NoError(t, m.RegisterResources(logrus.New(), reg))

	return func(uri string) (string, error) {
		for _, tmpl := range reg.templates {
			if tmpl.Pattern.MatchString(strings.SplitN(uri, "?", 2)[0]) {
				return tmpl.Handler(context.Background(), uri)
			}
		}

		t.Fatalf("no resource template matches %s", uri)

		return "", nil
	}
}

const emptyResult = `{"meta":[],"data":[],"rows":0}`

func nameRows(names ...string) string {
	rows := make([]string, 0, len(names))
	for _, n := range names {
		rows = append(rows, `{"name":"`+n+`"}`)
	}

	return `{"meta":[{"name":"name"}],"data":[` + strings.Join(rows, ",") + `]}`
}

func TestSchemaResourcesRefuseDatasourceOutsideCallersView(t *testing.T) {
	caller := &fakeCaller{
		datasources: []types.DatasourceInfo{
			{Type: "clickhouse", Name: "mine-b"},
			{Type: "clickhouse", Name: "mine-a"},
			{Type: "prometheus", Name: "mine-prom"},
		},
		respond: func(string) string { return emptyResult },
	}
	read := schemaResources(t, caller)

	for _, uri := range []string{
		"clickhouse://tables/not-mine",
		"clickhouse://tables/not-mine?include=tables",
		"clickhouse://tables/not-mine/sample_db",
		"clickhouse://tables/not-mine/sample_db/sample_table",
		"clickhouse://tables/mine-prom/sample_db/sample_table",
	} {
		t.Run(uri, func(t *testing.T) {
			_, err := read(uri)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "not found: available clusters are mine-a, mine-b")
			if !strings.Contains(uri, "mine-prom") {
				assert.NotContains(t, err.Error(), "mine-prom")
			}
		})
	}

	assert.Empty(t, caller.queries)
}

func TestTableDetailReadsLiveAsCaller(t *testing.T) {
	caller := &fakeCaller{
		datasources: []types.DatasourceInfo{{Type: "clickhouse", Name: "sample-cluster"}},
		respond: func(sql string) string {
			if sql != "SHOW CREATE TABLE `sample_db`.`sample_table`" {
				return `{"error":{"code":60,"message":"unknown table"}}`
			}

			return `{"meta":[{"name":"statement"}],"data":[{"statement":"CREATE TABLE sample_db.sample_table\n(\n    ` +
				"`sample_key` UInt64,\\n    `sample_value` String" +
				`\n)\nENGINE = MergeTree PARTITION BY sample_key ORDER BY sample_key"}]}`
		},
	}
	read := schemaResources(t, caller)

	out, err := read("clickhouse://tables/sample-cluster/sample_db/sample_table")
	require.NoError(t, err)

	require.Len(t, caller.queries, 1)
	assert.Equal(t, "sample-cluster", caller.queries[0].datasource)
	assert.Equal(t, "SHOW CREATE TABLE `sample_db`.`sample_table`", caller.queries[0].sql)
	assert.Equal(t, "JSON", caller.queries[0].params.Get("default_format"))

	var resp TableDetailResponse
	require.NoError(t, json.Unmarshal([]byte(out), &resp))

	assert.Equal(t, "sample-cluster", resp.Cluster)
	require.NotNil(t, resp.Table)
	assert.Equal(t, "sample_db", resp.Table.Database)
	assert.Equal(t, "sample_table", resp.Table.Name)
	assert.Equal(t, "MergeTree", resp.Table.Engine)
	assert.Equal(t, []TableColumn{
		{Name: "sample_key", Type: "UInt64"},
		{Name: "sample_value", Type: "String"},
	}, resp.Table.Columns)

	_, err = read("clickhouse://tables/sample-cluster/sample_db/missing_table")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `not found in cluster "sample-cluster"`)
}

func refinedCaller() *fakeCaller {
	return &fakeCaller{
		datasources: []types.DatasourceInfo{{Type: "clickhouse", Name: "clickhouse-refined"}},
		respond: func(sql string) string {
			switch sql {
			case "SELECT currentDatabase() AS db":
				return `{"meta":[{"name":"db"}],"data":[{"db":"default"}]}`
			case "SHOW TABLES":
				return nameRows()
			case "SHOW DATABASES":
				return nameRows("default", "holesky", "mainnet", "system")
			case "SHOW TABLES FROM `mainnet`":
				return nameRows("fct_block", "fct_attestation", "fct_block_local")
			case "SHOW TABLES FROM `holesky`":
				return nameRows("fct_block")
			}

			return emptyResult
		},
	}
}

func TestClusterTablesHandler(t *testing.T) {
	read := schemaResources(t, refinedCaller())

	out, err := read("clickhouse://tables/clickhouse-refined")
	require.NoError(t, err)

	var resp TablesListResponse
	require.NoError(t, json.Unmarshal([]byte(out), &resp))

	require.Len(t, resp.Clusters, 1)
	summary := resp.Clusters["clickhouse-refined"]
	require.NotNil(t, summary)
	assert.Equal(t, 3, summary.TableCount)
	assert.Equal(t, 2, summary.DatabaseCount)
	assert.Equal(t, []*DatabaseSummary{
		{Name: "holesky", TableCount: 1},
		{Name: "mainnet", TableCount: 2},
	}, summary.Databases)
	assert.Empty(t, summary.Tables)
}

func TestClusterTablesHandlerFullTableOptIn(t *testing.T) {
	read := schemaResources(t, refinedCaller())

	out, err := read("clickhouse://tables/clickhouse-refined?include=tables")
	require.NoError(t, err)

	var resp TablesListResponse
	require.NoError(t, json.Unmarshal([]byte(out), &resp))

	require.Len(t, resp.Clusters, 1)
	summary := resp.Clusters["clickhouse-refined"]
	require.NotNil(t, summary)
	assert.Equal(t, 3, summary.TableCount)
	assert.Equal(t, []*TableSummary{
		{Database: "holesky", Name: "fct_block"},
		{Database: "mainnet", Name: "fct_attestation"},
		{Database: "mainnet", Name: "fct_block"},
	}, summary.Tables)
	assert.Empty(t, summary.Databases)
}

func TestDatabaseTablesHandler(t *testing.T) {
	caller := refinedCaller()
	read := schemaResources(t, caller)

	out, err := read("clickhouse://tables/clickhouse-refined/mainnet")
	require.NoError(t, err)

	assert.Equal(t, []string{"SHOW TABLES FROM `mainnet`"}, caller.sqls())

	var resp TablesListResponse
	require.NoError(t, json.Unmarshal([]byte(out), &resp))

	require.Len(t, resp.Clusters, 1)
	assert.Equal(t, []*TableSummary{
		{Database: "mainnet", Name: "fct_attestation"},
		{Database: "mainnet", Name: "fct_block"},
	}, resp.Clusters["clickhouse-refined"].Tables)
	assert.Equal(t, 2, resp.Clusters["clickhouse-refined"].TableCount)
}
