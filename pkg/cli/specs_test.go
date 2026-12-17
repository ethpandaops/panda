package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

func TestSpecsCommandsCallTheSpecsOperations(t *testing.T) {
	calls := operationServer(t, map[string]operationAnswer{
		operations.SpecsGetConstant.ID:   {contentType: "application/json", body: `{"name":"MAX_BLOBS_PER_BLOCK","value":"6","fork":"deneb"}`},
		operations.SpecsListConstants.ID: {contentType: "application/json", body: `{"constants":[{"name":"MAX_EFFECTIVE_BALANCE_ELECTRA","value":"2048000000000","fork":"electra"}],"count":1}`},
		operations.SpecsGetSpec.ID:       {contentType: "application/json", body: `{"fork":"electra","topic":"beacon-chain","title":"Electra -- The Beacon Chain","content":"# Electra -- The Beacon Chain","url":"https://github.com/ethereum/consensus-specs"}`},
	})

	t.Cleanup(func() { specsFork, specsPrefix = "", "" })

	out, err := runCommand(t, "text", "specs", "constant", "MAX_BLOBS_PER_BLOCK", "--fork", "deneb")
	require.NoError(t, err)
	assert.Equal(t, "MAX_BLOBS_PER_BLOCK = 6 (deneb)\n", out)

	out, err = runCommand(t, "text", "specs", "constants", "--prefix", "MAX_", "--fork", "electra")
	require.NoError(t, err)
	assert.Contains(t, out, "MAX_EFFECTIVE_BALANCE_ELECTRA  2048000000000  electra")

	out, err = runCommand(t, "text", "specs", "get", "electra", "beacon-chain")
	require.NoError(t, err)
	assert.Equal(t, "# Electra -- The Beacon Chain\n", out)

	assert.Equal(t, []recordedOperation{
		{id: "specs.get_constant", args: map[string]any{"name": "MAX_BLOBS_PER_BLOCK", "fork": "deneb"}},
		{id: "specs.list_constants", args: map[string]any{"prefix": "MAX_", "fork": "electra"}},
		{id: "specs.get_spec", args: map[string]any{"fork": "electra", "topic": "beacon-chain"}},
	}, *calls)

	out, err = runCommand(t, "json", "specs", "constant", "MAX_BLOBS_PER_BLOCK")
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"MAX_BLOBS_PER_BLOCK","value":"6","fork":"deneb"}`, out)
}
