package clickhouse

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/types"
)

// TestClusterTablesMergeDefaultAndPerDatabaseTables guards against the
// default-database short-circuit: a non-empty default database must not hide
// tables living in other databases of the same cluster.
func TestClusterTablesMergeDefaultAndPerDatabaseTables(t *testing.T) {
	caller := &fakeCaller{
		datasources: []types.DatasourceInfo{{Type: "clickhouse", Name: "clickhouse-raw"}},
		respond: func(sql string) string {
			switch sql {
			case "SELECT currentDatabase() AS db":
				return `{"meta":[{"name":"db"}],"data":[{"db":"default"}]}`
			case "SHOW TABLES":
				return nameRows("beacon_api_eth_v1_events_block")
			case "SHOW DATABASES":
				return nameRows("default", "external", "system")
			case "SHOW TABLES FROM `external`":
				return nameRows("otel_logs")
			}

			return emptyResult
		},
	}
	read := schemaResources(t, caller)

	out, err := read("clickhouse://tables/clickhouse-raw?include=tables")
	require.NoError(t, err)

	var resp TablesListResponse
	require.NoError(t, json.Unmarshal([]byte(out), &resp))

	require.Contains(t, resp.Clusters, "clickhouse-raw")
	assert.Equal(t, []*TableSummary{
		{Database: "default", Name: "beacon_api_eth_v1_events_block"},
		{Database: "external", Name: "otel_logs"},
	}, resp.Clusters["clickhouse-raw"].Tables)

	for _, q := range caller.queries {
		assert.Equal(t, "clickhouse-raw", q.datasource)
	}
}
