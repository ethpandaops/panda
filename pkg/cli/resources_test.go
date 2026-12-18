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
	assert.JSONEq(t, `{"uri":"panda://getting-started","mime_type":"text/markdown","content":"guide content"}`, out)
}

func TestReadOffersTheCandidatesTheServerSuggests(t *testing.T) {
	operationServer(t, map[string]operationAnswer{
		operations.ResourcesRead.ID: {status: http.StatusBadRequest, contentType: "application/json",
			body: `{"error":"unknown resource","candidates":[{"uri":"runbooks://finality_delay","title":"Finality delay","kind":"runbook","score":0.9}]}`},
	})

	_, err := runCommand(t, "text", "read", "runbooks://finality")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "panda read runbooks://finality_delay  — Finality delay")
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

func TestResourcesReadHasGetAliasAndListSubcommand(t *testing.T) {
	assert.Contains(t, resourcesReadCmd.Aliases, "get")

	var foundList bool
	for _, cmd := range resourcesCmd.Commands() {
		if cmd.Name() == "list" {
			foundList = true
			break
		}
	}

	assert.True(t, foundList)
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
