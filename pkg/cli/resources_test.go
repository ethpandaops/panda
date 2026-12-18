package cli

import (
	"context"
	"net/http"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

func TestResourceCommandsCallResourcesRead(t *testing.T) {
	calls := operationServer(t, map[string]operationAnswer{
		operations.ResourcesRead.ID: {contentType: "text/markdown", body: "guide content"},
	})

	for _, args := range [][]string{
		{"resources", "panda://getting-started"},
		{"resources", "read", "panda://getting-started"},
		{"read", "panda://getting-started"},
	} {
		*calls = nil

		out, err := runCommand(t, "text", args...)
		require.NoError(t, err, args)
		assert.Equal(t, "guide content", out, args)
		assert.Equal(t, []recordedOperation{{id: "resources.read", args: map[string]any{"uri": "panda://getting-started"}}}, *calls, args)
	}

	out, err := runCommand(t, "json", "resources", "read", "panda://getting-started")
	require.NoError(t, err)
	assert.JSONEq(t, `{"mime_type":"text/markdown","content":"guide content"}`, out)
}

func TestReadOffersTheCandidatesTheServerSuggests(t *testing.T) {
	operationServer(t, map[string]operationAnswer{
		operations.ResourcesRead.ID: {status: http.StatusBadRequest, contentType: "application/json",
			body: `{"error":"unknown resource","candidates":[{"uri":"runbooks://finality_delay","title":"Finality delay","kind":"runbook","score":0.9}]}`},
	})

	for _, args := range [][]string{{"read"}, {"resources", "read"}, {"resources"}} {
		_, err := runCommand(t, "text", append(args, "runbooks://finality")...)
		require.Error(t, err, args)
		assert.Contains(t, err.Error(), "panda read runbooks://finality_delay  — Finality delay", args)
	}
}

func TestFailedCommandsPrintTheHintOfTheirFailure(t *testing.T) {
	operationServer(t, map[string]operationAnswer{
		operations.ClickHouseQuery.ID:      {status: http.StatusBadRequest, contentType: "application/json", body: `{"error":"Code: 60. DB::Exception: Unknown table expression identifier 'nope'. (UNKNOWN_TABLE)"}`},
		operations.CBTGetExternalBounds.ID: {status: http.StatusNotFound, contentType: "application/json", body: `{"error":"model not found"}`},
	})

	for _, tc := range []struct {
		args []string
		hint string
	}{
		{[]string{"clickhouse", "query", "xatu", "SELECT * FROM nope"}, "hint: ClickHouse could not find that table. List real tables with 'panda schema xatu'."},
		{[]string{"clickhouse", "xatu", "SELECT * FROM nope"}, "hint: ClickHouse could not find that table."},
		{[]string{"cbt", "bounds", "mainnet", "mainnet.fct_block"}, "hint: 'bounds' covers external source models; for transformations (fct_*/int_*/dim_*) use 'panda cbt coverage mainnet mainnet.fct_block'"},
		{[]string{"clickhouse", "query-raw", "xatu", "SELECT * FROM nope"}, "hint: ClickHouse could not find that table."},
		{[]string{"cbt", "bounds", "mainnet"}, ""},
	} {
		_, err := runCommand(t, "text", tc.args...)
		require.Error(t, err, tc.args)

		if tc.hint == "" {
			assert.NotContains(t, err.Error(), "covers external", tc.args)
		} else {
			assert.Contains(t, err.Error(), tc.hint, tc.args)
		}
	}
}

func TestRunResourcesListsWithoutURI(t *testing.T) {
	calls := operationServer(t, map[string]operationAnswer{
		operations.ResourcesList.ID: {contentType: "application/json", body: `{"resources":[{"uri":"panda://getting-started","name":"Getting Started","description":"Start here"}],
			"templates":[{"uri_template":"clickhouse://tables/{datasource}","name":"Tables"}]}`},
	})

	for _, args := range [][]string{{"resources"}, {"resources", "list"}} {
		*calls = nil

		out, err := runCommand(t, "text", args...)
		require.NoError(t, err, args)
		assert.Equal(t, []recordedOperation{{id: "resources.list", args: map[string]any{}}}, *calls, args)
		assert.Contains(t, out, "panda://getting-started", args)
		assert.Contains(t, out, "clickhouse://tables/{datasource}", args)
	}
}

func TestResourcesReadHasGetAlias(t *testing.T) {
	calls := operationServer(t, map[string]operationAnswer{
		operations.ResourcesRead.ID: {contentType: "text/markdown", body: "guide content"},
	})

	out, err := runCommand(t, "text", "resources", "get", "panda://getting-started")
	require.NoError(t, err)
	assert.Equal(t, "guide content", out)
	assert.Equal(t, []recordedOperation{{id: "resources.read", args: map[string]any{"uri": "panda://getting-started"}}}, *calls)
}

func setOutputFormat(t *testing.T, value string) {
	t.Helper()

	original := outputFormat
	outputFormat = value
	t.Cleanup(func() { outputFormat = original })
}

func testCommand() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	return cmd
}
