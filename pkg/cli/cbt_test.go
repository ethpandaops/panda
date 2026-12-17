package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

const cbtCoverageJSON = `{"coverage":[{"id":"mainnet.fct_block_arrival_by_node","ranges":[{"interval":36,"position":1797539939},{"interval":1456715,"position":1796083200}]}],"total":1}`

func TestCBTCommandsCallTheirOperations(t *testing.T) {
	t.Cleanup(func() { cbtCoverageAt = -1 })

	calls := operationServer(t, map[string]operationAnswer{
		operations.CBTGetExternalBounds.ID: {contentType: "application/json", body: `{"bounds":[{"id":"default.canonical_beacon_block","min":1606824023,` +
			`"max":1797540035,"last_incremental_scan":"2026-12-17T20:36:57.523308722Z"}],"total":1}`},
		operations.CBTGetTransformationCoverage.ID: {contentType: "application/json", body: cbtCoverageJSON},
		operations.CBTDebugCoverage.ID: {contentType: "application/json", body: `{"model_id":"mainnet.fct_block","position":1749600000,"interval":12,"can_process":true,` +
			`"model_coverage":{"has_data":true,"first_position":1606824023,"last_end_position":1797540035},"dependencies":[],` +
			`"validation":{"in_bounds":true,"has_dependency_gaps":false}}`},
		operations.CBTGetExternalModel.ID: {contentType: "application/json", body: `{"id":"default.canonical_beacon_block","database":"default","table":"canonical_beacon_block"}`},
		operations.CBTLinkModel.ID:        {contentType: "application/json", body: `{"url":"https://cbt.mainnet.ethpandaops.io/models/mainnet/fct_block"}`},
	})

	for _, tc := range []struct {
		args []string
		want recordedOperation
		out  []string
	}{
		{
			[]string{"cbt", "bounds", "mainnet", "default.canonical_beacon_block"},
			recordedOperation{id: "cbt.get_external_bounds", args: map[string]any{"network": "mainnet", "id": "default.canonical_beacon_block"}},
			[]string{"default.canonical_beacon_block  1606824023..1797540035  (2020-12-01T12:00:23Z → 2026-12-17T20:40:35Z)  last_scan=2026-12-17T20:36:57Z"},
		},
		{
			[]string{"cbt", "coverage", "mainnet", "--at=-1"},
			recordedOperation{id: "cbt.get_transformation_coverage", args: map[string]any{"network": "mainnet"}},
			[]string{"(2 ranges — gaps between them are unprocessed)", "position=1797539939 interval=36  (2026-12-17T20:38:59Z → 2026-12-17T20:39:35Z)"},
		},
		{
			[]string{"cbt", "coverage", "mainnet", "mainnet.fct_block", "--at=1749600000"},
			recordedOperation{id: "cbt.debug_coverage", args: map[string]any{"network": "mainnet", "id": "mainnet.fct_block", "position": float64(1749600000)}},
			[]string{`"can_process": true`},
		},
		{
			[]string{"cbt", "external", "mainnet", "default.canonical_beacon_block"},
			recordedOperation{id: "cbt.get_external_model", args: map[string]any{"network": "mainnet", "id": "default.canonical_beacon_block"}},
			[]string{`"table": "canonical_beacon_block"`},
		},
		{
			[]string{"cbt", "link", "mainnet", "mainnet.fct_block"},
			recordedOperation{id: "cbt.link_model", args: map[string]any{"network": "mainnet", "id": "mainnet.fct_block"}},
			[]string{"https://cbt.mainnet.ethpandaops.io/models/mainnet/fct_block\n"},
		},
	} {
		*calls = nil

		out, err := runCommand(t, "text", tc.args...)
		require.NoError(t, err, tc.args)
		assert.Equal(t, []recordedOperation{tc.want}, *calls, tc.args)

		for _, want := range tc.out {
			assert.Contains(t, out, want, tc.args)
		}
	}

	*calls = nil

	out, err := runCommand(t, "json", "cbt", "coverage", "mainnet", "--at=-1")
	require.NoError(t, err)
	assert.JSONEq(t, cbtCoverageJSON, out, "--json prints the operation's result")

	_, err = runCommand(t, "text", "cbt", "coverage", "mainnet", "--at=5")
	assert.Error(t, err, "--at needs a model")
	assert.Len(t, *calls, 1, "a refused command never reaches the server")
}
