package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

func TestBlockArchiveCommandsCallTheirOperations(t *testing.T) {
	t.Cleanup(func() { blockArchiveNetworksAll = false })

	root := "0x" + strings.Repeat("ab", 32)
	block := `{"fork":"fulu","block":{"message":{"slot":2000000}}}`
	calls := operationServer(t, map[string]operationAnswer{
		operations.BlockArchiveListNetworks.ID: {contentType: "application/json", body: `{"networks":[{"name":"hoodi","status":"active","source":"static","polling":true}]}`},
		operations.BlockArchiveGetBlockJSON.ID: {contentType: "application/json", body: block},
		operations.BlockArchiveLink.ID:         {contentType: "application/json", body: `{"url":"https://archive.example/hoodi/2000000/","download_url":"https://archive.example/hoodi/2000000/` + root + `.ssz"}`},
	})

	for _, tc := range []struct {
		args []string
		want recordedOperation
		out  []string
	}{
		{
			[]string{"block-archive", "networks", "--all=false"},
			recordedOperation{id: "block_archive.list_networks", args: map[string]any{"active": true}},
			[]string{"NETWORK  STATUS  POLLING  SOURCE", "hoodi    active  yes      static"},
		},
		{
			[]string{"block-archive", "networks", "--all"},
			recordedOperation{id: "block_archive.list_networks", args: map[string]any{}},
			[]string{"hoodi"},
		},
		{
			[]string{"block-archive", "get", "hoodi", "2000000", root},
			recordedOperation{id: "block_archive.get_block_json", args: map[string]any{"network": "hoodi", "slot": float64(2000000), "block_root": root}},
			[]string{`"fork": "fulu"`},
		},
		{
			[]string{"block-archive", "link", "hoodi", "2000000", root},
			recordedOperation{id: "block_archive.link", args: map[string]any{"network": "hoodi", "slot": float64(2000000), "block_root": root}},
			[]string{"https://archive.example/hoodi/2000000/\n"},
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

	_, err := runCommand(t, "text", "block-archive", "get", "hoodi", "slot-1", root)
	assert.Error(t, err)
	assert.Empty(t, *calls, "an invalid slot never reaches the server")
}
