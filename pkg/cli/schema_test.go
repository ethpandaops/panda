package cli

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clickhousemodule "github.com/ethpandaops/panda/modules/clickhouse"
)

func TestRunSchemaAcceptsQualifiedTableAndPrintsKeys(t *testing.T) {
	detail, err := json.Marshal(clickhousemodule.TableDetailResponse{
		Cluster: "clickhouse-refined",
		Table: &clickhousemodule.TableSchema{
			Database:    "mainnet",
			Name:        "blocks",
			Engine:      "MergeTree",
			PartitionBy: "toYYYYMM(slot_time)",
			OrderBy:     "(slot_time, root)",
			PrimaryKey:  "slot_time",
			Columns: []clickhousemodule.TableColumn{{
				Name: "slot_time",
				Type: "DateTime",
			}},
		},
	})
	require.NoError(t, err)

	server := serveOperations(t, "application/json", string(detail))

	output := captureStdout(t, func() {
		err := runSchema(testCommand(), []string{"clickhouse-refined", "mainnet.blocks"})
		require.NoError(t, err)
	})

	assert.Equal(t, `{"uri":"clickhouse://tables/clickhouse-refined/mainnet/blocks"}`, server.args)
	assert.Contains(t, output, "mainnet.blocks")
	assert.Contains(t, output, "MergeTree")
	assert.Contains(t, output, "toYYYYMM(slot_time)")
	assert.Contains(t, output, "(slot_time, root)")
}

func TestSchemaArgsRejectsSQLClausesAndPlaceholders(t *testing.T) {
	err := schemaArgs(testCommand(), []string{"cluster", "database", "table", "FINAL"})
	require.Error(t, err)

	err = schemaArgs(testCommand(), []string{"cluster", "{network}.table"})
	require.Error(t, err)
}
