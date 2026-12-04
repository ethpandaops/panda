package clickhouse

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/types"
)

func TestTableDetailCopiesKeyClausesFromLocalBackingTable(t *testing.T) {
	const (
		distSQL  = "SHOW CREATE TABLE `sample_db`.`synthetic_dist`"
		localSQL = "SHOW CREATE TABLE `sample_db`.`synthetic_dist_local`"
	)

	caller := &fakeCaller{
		datasources: []types.DatasourceInfo{{Type: "clickhouse", Name: "synthetic-cluster"}},
		respond: func(sql string) string {
			switch sql {
			case distSQL:
				return `{"meta":[{"name":"statement"}],"data":[{"statement":"CREATE TABLE sample_db.synthetic_dist\n(\n    ` +
					"`sample_id` UInt64,\\n    `sample_value` String" +
					`\n)\nENGINE = Distributed(cluster, sample_db, synthetic_dist_local, rand())"}]}`
			case localSQL:
				return `{"meta":[{"name":"statement"}],"data":[{"statement":"CREATE TABLE sample_db.synthetic_dist_local\n(\n    ` +
					"`sample_id` UInt64,\\n    `sample_value` String" +
					`\n)\nENGINE = ReplicatedMergeTree PARTITION BY intDiv(sample_id, 32) ORDER BY (sample_id, sample_value) PRIMARY KEY sample_id"}]}`
			}

			return emptyResult
		},
	}
	read := schemaResources(t, caller)

	out, err := read("clickhouse://tables/synthetic-cluster/sample_db/synthetic_dist")
	require.NoError(t, err)

	assert.Equal(t, []string{distSQL, localSQL}, caller.sqls())

	var resp TableDetailResponse
	require.NoError(t, json.Unmarshal([]byte(out), &resp))
	require.NotNil(t, resp.Table)

	assert.Equal(t, "Distributed", resp.Table.Engine)
	assert.Equal(t, "intDiv(sample_id, 32)", resp.Table.PartitionBy)
	assert.Equal(t, "(sample_id, sample_value)", resp.Table.OrderBy)
	assert.Equal(t, "sample_id", resp.Table.PrimaryKey)
}
