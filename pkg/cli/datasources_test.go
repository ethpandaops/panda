package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

const datasourcesJSON = `{"datasources":[
	{"type":"clickhouse","name":"warehouse","description":"long operational notes","contents":[{"dataset":"metrics"},{"dataset":"metrics"}]},
	{"type":"prometheus","name":"metrics","description":"cluster notes"}
]}`

func TestRunDatasourcesDefaultIsCompact(t *testing.T) {
	operationServer(t, map[string]operationAnswer{operations.DatasourcesList.ID: {contentType: "application/json", body: datasourcesJSON}})
	setDatasourcesFlags(t, "", false)

	output, err := runCommand(t, "text", "datasources")
	require.NoError(t, err)

	assert.Contains(t, output, "clickhouse")
	assert.Contains(t, output, "warehouse")
	assert.Contains(t, output, "metrics\n")
	assert.NotContains(t, output, "metrics, metrics")
	assert.NotContains(t, output, "long operational notes")
}

func TestRunDatasourcesDetailsIncludesDescription(t *testing.T) {
	operationServer(t, map[string]operationAnswer{operations.DatasourcesList.ID: {contentType: "application/json", body: datasourcesJSON}})
	setDatasourcesFlags(t, "", false)

	output, err := runCommand(t, "text", "datasources", "--details")
	require.NoError(t, err)

	assert.Contains(t, output, "cluster notes")
}

func TestDatasourceListingsCallDatasourcesListWithTheirType(t *testing.T) {
	calls := operationServer(t, map[string]operationAnswer{operations.DatasourcesList.ID: {contentType: "application/json", body: datasourcesJSON}})

	for _, run := range []struct {
		args []string
		want map[string]any
	}{
		{[]string{"datasources"}, map[string]any{}},
		{[]string{"datasources", "--type", "prometheus"}, map[string]any{"type": "prometheus"}},
		{[]string{"clickhouse", "list-datasources"}, map[string]any{"type": "clickhouse"}},
		{[]string{"prometheus", "list-datasources"}, map[string]any{"type": "prometheus"}},
		{[]string{"ethnode", "list-datasources"}, map[string]any{"type": "ethnode"}},
		{[]string{"benchmarkoor", "datasources"}, map[string]any{"type": "benchmarkoor"}},
	} {
		*calls = nil
		setDatasourcesFlags(t, "", false)

		out, err := runCommand(t, "text", run.args...)
		require.NoError(t, err, run.args)
		assert.Equal(t, []recordedOperation{{id: "datasources.list", args: run.want}}, *calls, run.args)
		assert.Contains(t, out, "warehouse", run.args)

		out, err = runCommand(t, "json", run.args...)
		require.NoError(t, err, run.args)
		assert.JSONEq(t, datasourcesJSON, out, "%v --json prints the operation's result", run.args)
	}
}

func setDatasourcesFlags(t *testing.T, datasourceType string, details bool) {
	t.Helper()

	originalType := datasourcesType
	originalDetails := datasourcesDetails
	datasourcesType = datasourceType
	datasourcesDetails = details
	t.Cleanup(func() {
		datasourcesType = originalType
		datasourcesDetails = originalDetails
	})
}
