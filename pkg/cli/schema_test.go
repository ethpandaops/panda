package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clickhousemodule "github.com/ethpandaops/panda/modules/clickhouse"
)

func TestRunSchemaAcceptsQualifiedTableAndPrintsKeys(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/resources/read" {
			http.NotFound(w, r)
			return
		}

		assert.Equal(t, "clickhouse://tables/clickhouse-refined/mainnet/blocks", r.URL.Query().Get("uri"))

		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(clickhousemodule.TableDetailResponse{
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
	}))
	defer server.Close()

	setClientConfig(t, server.URL)
	setOutputFormat(t, "text")

	output := captureStdout(t, func() {
		err := runSchema(testCommand(), []string{"clickhouse-refined", "mainnet.blocks"})
		require.NoError(t, err)
	})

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
