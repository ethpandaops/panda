package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

const (
	forkyFrameID     = "0d2855c9-cf83-4b0a-9d83-041f25d39bd5"
	tracoorCaptureID = "11111111-2222-3333-4444-555555555555"
)

func runCommandWithFlags(t *testing.T, format string, args ...string) (string, error) {
	t.Helper()

	cmd, _, err := rootCmd.Find(args)
	require.NoError(t, err)

	defer cmd.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
		if slice, ok := f.Value.(pflag.SliceValue); ok {
			_ = slice.Replace(nil)
		} else {
			_ = f.Value.Set(f.DefValue)
		}

		f.Changed = false
	})

	return runCommand(t, format, args...)
}

func serverSampleAnswers(t *testing.T) map[string]operationAnswer {
	t.Helper()

	data, err := os.ReadFile("../server/testdata/operation_parity.json")
	require.NoError(t, err)

	var golden struct {
		Calls map[string]struct {
			HTTP struct {
				Status      int    `json:"status"`
				ContentType string `json:"content_type"`
				Body        string `json:"body"`
			} `json:"http"`
		} `json:"calls"`
	}
	require.NoError(t, json.Unmarshal(data, &golden))

	answers := map[string]operationAnswer{}

	for row, call := range golden.Calls {
		body := strings.ReplaceAll(call.HTTP.Body, "{<volatile>,", `{"id":"00000000-0000-0000-0000-000000000000",`)

		id, sample := strings.CutSuffix(row, " sample")
		if sample && call.HTTP.Status == http.StatusOK && !strings.Contains(body, "<volatile>") {
			answers[id] = operationAnswer{contentType: call.HTTP.ContentType, body: body}
		}
	}

	return answers
}

func TestNetworkServiceCommandsSendTheirOperationsArguments(t *testing.T) {
	answers := serverSampleAnswers(t)
	for _, id := range []string{operations.DoraLinkAddress.ID, operations.DoraLinkBlock.ID, operations.TracoorDownloadURL.ID} {
		answers[id] = operationAnswer{contentType: "application/json", body: `{"url":"https://example.com/link"}`}
	}

	answers[operations.TracoorListUniqueValues.ID] = operationAnswer{contentType: "application/json", body: `{"node":["n1"],"slot":["1"]}`}
	calls := operationServer(t, answers)

	for _, tc := range []struct {
		command []string
		want    recordedOperation
	}{
		{[]string{"dora", "networks"}, recordedOperation{"dora.list_networks", map[string]any{}}},
		{[]string{"dora", "overview", "hoodi"}, recordedOperation{"dora.get_network_overview", map[string]any{"network": "hoodi"}}},
		{[]string{"dora", "validators", "hoodi"}, recordedOperation{"dora.get_validators", map[string]any{"network": "hoodi"}}},
		{
			[]string{"dora", "validators", "hoodi", "--limit", "20", "--status", "active_exiting"},
			recordedOperation{"dora.get_validators", map[string]any{"network": "hoodi", "limit": float64(20), "status": "active_exiting"}},
		},
		{[]string{"dora", "slot", "hoodi", "1000000"}, recordedOperation{"dora.get_slot", map[string]any{"network": "hoodi", "slot_or_hash": "1000000"}}},
		{[]string{"dora", "epoch", "hoodi", "latest"}, recordedOperation{"dora.get_epoch", map[string]any{"network": "hoodi", "epoch": "latest"}}},
		{[]string{"dora", "link", "validator", "hoodi", "1"}, recordedOperation{"dora.link_validator", map[string]any{"network": "hoodi", "index_or_pubkey": "1"}}},
		{[]string{"dora", "link", "slot", "hoodi", "5"}, recordedOperation{"dora.link_slot", map[string]any{"network": "hoodi", "slot_or_hash": "5"}}},
		{[]string{"dora", "link", "epoch", "hoodi", "7"}, recordedOperation{"dora.link_epoch", map[string]any{"network": "hoodi", "epoch": "7"}}},
		{[]string{"dora", "link", "address", "hoodi", "0xab"}, recordedOperation{"dora.link_address", map[string]any{"network": "hoodi", "address": "0xab"}}},
		{[]string{"dora", "link", "block", "hoodi", "9"}, recordedOperation{"dora.link_block", map[string]any{"network": "hoodi", "number_or_hash": "9"}}},
		{[]string{"forky", "networks"}, recordedOperation{"forky.list_networks", map[string]any{}}},
		{[]string{"forky", "now", "mainnet"}, recordedOperation{"forky.get_now", map[string]any{"network": "mainnet"}}},
		{[]string{"forky", "spec", "mainnet"}, recordedOperation{"forky.get_spec", map[string]any{"network": "mainnet"}}},
		{[]string{"forky", "frames", "mainnet"}, recordedOperation{"forky.list_frames", map[string]any{"network": "mainnet", "limit": float64(100)}}},
		{
			[]string{"forky", "frames", "mainnet", "--slot", "0", "--label", "reorg", "--label", "late", "--client", "teku", "--event-source", "xatu_reorg_event", "--after", "2026-12-16T00:00:00Z", "--offset", "5", "--limit", "10"},
			recordedOperation{"forky.list_frames", map[string]any{
				"network": "mainnet", "slot": float64(0), "labels": []any{"reorg", "late"}, "consensus_client": "teku",
				"event_source": "xatu_reorg_event", "after": "2026-12-16T00:00:00Z", "offset": float64(5), "limit": float64(10),
			}},
		},
		{[]string{"forky", "nodes", "mainnet", "--epoch", "3"}, recordedOperation{"forky.list_nodes", map[string]any{"network": "mainnet", "epoch": float64(3), "limit": float64(100)}}},
		{[]string{"forky", "slots", "mainnet", "--node", "n"}, recordedOperation{"forky.list_slots", map[string]any{"network": "mainnet", "node": "n", "limit": float64(100)}}},
		{[]string{"forky", "epochs", "mainnet", "--before", "2026-12-16T00:00:00Z"}, recordedOperation{"forky.list_epochs", map[string]any{"network": "mainnet", "before": "2026-12-16T00:00:00Z", "limit": float64(100)}}},
		{[]string{"forky", "labels", "mainnet", "--limit", "200"}, recordedOperation{"forky.list_labels", map[string]any{"network": "mainnet", "limit": float64(200)}}},
		{[]string{"forky", "frame", "mainnet", forkyFrameID}, recordedOperation{"forky.get_frame", map[string]any{"network": "mainnet", "frame_id": forkyFrameID}}},
		{[]string{"forky", "link", "frame", "mainnet", forkyFrameID}, recordedOperation{"forky.link_frame", map[string]any{"network": "mainnet", "frame_id": forkyFrameID}}},
		{[]string{"forky", "link", "node", "mainnet", "a/b"}, recordedOperation{"forky.link_node", map[string]any{"network": "mainnet", "node": "a/b"}}},
		{[]string{"tracoor", "networks"}, recordedOperation{"tracoor.list_networks", map[string]any{}}},
		{[]string{"tracoor", "config", "mainnet"}, recordedOperation{"tracoor.get_config", map[string]any{"network": "mainnet"}}},
		{[]string{"tracoor", "states", "mainnet"}, recordedOperation{"tracoor.list_artifacts", map[string]any{"network": "mainnet", "artifact": "beacon_state", "limit": float64(100)}}},
		{
			[]string{"tracoor", "states", "mainnet", "--slot", "0", "--implementation", "teku", "--root", "0xaa", "--id", tracoorCaptureID, "--order", "slot ASC", "--offset", "3"},
			recordedOperation{"tracoor.list_artifacts", map[string]any{
				"network": "mainnet", "artifact": "beacon_state", "slot": float64(0), "beacon_implementation": "teku",
				"state_root": "0xaa", "id": tracoorCaptureID, "order_by": "slot ASC", "offset": float64(3), "limit": float64(100),
			}},
		},
		{
			[]string{"tracoor", "bad-blobs", "mainnet", "--root", "0xbb", "--index", "2"},
			recordedOperation{"tracoor.list_artifacts", map[string]any{"network": "mainnet", "artifact": "beacon_bad_blob", "block_root": "0xbb", "index": float64(2), "limit": float64(100)}},
		},
		{
			[]string{"tracoor", "bad-execution-blocks", "mainnet", "--extra-data", "Titan", "--implementation", "geth", "--count"},
			recordedOperation{"tracoor.count_artifacts", map[string]any{"network": "mainnet", "artifact": "execution_bad_block", "block_extra_data": "Titan", "execution_implementation": "geth"}},
		},
		{
			[]string{"tracoor", "count", "mainnet", "execution_block_trace", "--block-number", "0", "--node-version", "geth/v1"},
			recordedOperation{"tracoor.count_artifacts", map[string]any{"network": "mainnet", "artifact": "execution_block_trace", "block_number": float64(0), "node_version": "geth/v1"}},
		},
		{
			[]string{"tracoor", "count", "mainnet", "beacon_bad_blob", "--root", "0xbb", "--index", "2"},
			recordedOperation{"tracoor.count_artifacts", map[string]any{"network": "mainnet", "artifact": "beacon_bad_blob", "block_root": "0xbb", "index": float64(2)}},
		},
		{
			[]string{"tracoor", "unique", "mainnet", "beacon_state", "node", "slot"},
			recordedOperation{"tracoor.list_unique_values", map[string]any{"network": "mainnet", "artifact": "beacon_state", "fields": []any{"node", "slot"}}},
		},
		{
			[]string{"tracoor", "url", "mainnet", "beacon_state", tracoorCaptureID},
			recordedOperation{"tracoor.download_url", map[string]any{"network": "mainnet", "artifact": "beacon_state", "id": tracoorCaptureID}},
		},
		{[]string{"tracoor", "link", "mainnet", "beacon_bad_block"}, recordedOperation{"tracoor.link_artifact", map[string]any{"network": "mainnet", "artifact": "beacon_bad_block"}}},
	} {
		*calls = nil

		_, err := runCommandWithFlags(t, "json", tc.command...)
		require.NoError(t, err, strings.Join(tc.command, " "))
		assert.Equal(t, []recordedOperation{tc.want}, *calls, strings.Join(tc.command, " "))
	}

	*calls = nil
	_, err := runCommandWithFlags(t, "text", "tracoor", "count", "mainnet", "beacon_cake")
	require.Error(t, err)
	assert.Empty(t, *calls, "an unknown artifact never reaches the server")
}

func TestNetworkServiceCommandsRenderTheirResults(t *testing.T) {
	overview, err := os.ReadFile("testdata/dora_network_overview.json")
	require.NoError(t, err)

	validators, err := os.ReadFile("testdata/dora_validators.json")
	require.NoError(t, err)

	operationServer(t, map[string]operationAnswer{
		operations.DoraListNetworks.ID:       {contentType: "application/json", body: `{"networks":[{"name":"hoodi","url":"https://dora.hoodi.example"}]}`},
		operations.DoraGetNetworkOverview.ID: {contentType: "application/json", body: string(overview)},
		operations.DoraGetValidators.ID:      {contentType: "application/json", body: string(validators)},
		operations.DoraLinkSlot.ID:           {contentType: "application/json", body: `{"url":"https://dora.hoodi.example/slot/5"}`},
		operations.ForkyListFrames.ID: {contentType: "application/json", body: `{"frames":[{"id":"` + forkyFrameID + `","node":"n1","fetched_at":"2026-12-16T00:00:02Z","wall_clock_slot":15879598,` +
			`"wall_clock_epoch":496237,"labels":[],"consensus_client":"teku","event_source":"xatu_polling"}],"total":521704}`},
		operations.ForkyListSlots.ID: {contentType: "application/json", body: `{"slots":[15879598,15879599],"total":2}`},
		operations.TracoorListArtifacts.ID: {contentType: "application/json", body: `{"artifact":"execution_bad_block","captures":[{"id":"` + tracoorCaptureID +
			`","node":"n1","fetched_at":"2026-09-25T22:41:08Z","network":"mainnet","node_version":"besu/v25.9.0","block_number":"26057506",` +
			`"block_hash":"0xad","execution_implementation":"besu"}]}`},
		operations.TracoorCountArtifacts.ID:   {contentType: "application/json", body: `{"artifact":"beacon_state","count":351118}`},
		operations.TracoorListUniqueValues.ID: {contentType: "application/json", body: `{"beacon_implementation":["lighthouse","teku"],"slot":[]}`},
	})

	for _, tc := range []struct {
		command []string
		want    []string
	}{
		{[]string{"dora", "networks"}, []string{"NAME", "hoodi  https://dora.hoodi.example"}},
		{[]string{"dora", "overview", "hoodi"}, []string{"Network:", "hoodi", "Current epoch start slot:    4610496", "Participation rate:          70.12%", "Data warning:                vote index incomplete"}},
		{[]string{"dora", "validators", "hoodi"}, []string{"2039.81942467 ETH", "2039 ETH", "ethpandaops", "1 of 1751517 validators"}},
		{[]string{"dora", "link", "slot", "hoodi", "5"}, []string{"https://dora.hoodi.example/slot/5\n"}},
		{[]string{"forky", "frames", "mainnet"}, []string{"Frames (521704 total):", "  " + forkyFrameID + "  slot=15879598  node=n1  client=teku  source=xatu_polling  fetched=2026-12-16T00:00:02Z"}},
		{[]string{"forky", "slots", "mainnet"}, []string{"15879598\n15879599\n"}},
		{[]string{"tracoor", "bad-execution-blocks", "mainnet"}, []string{"  block=26057506  n1 (besu)  hash=0xad  id=" + tracoorCaptureID + "  fetched_at=2026-09-25T22:41:08Z"}},
		{[]string{"tracoor", "count", "mainnet", "beacon_state"}, []string{"351118\n"}},
		{[]string{"tracoor", "unique", "mainnet", "beacon_state", "beacon_implementation", "slot"}, []string{"beacon_implementation:\n  lighthouse\n  teku\n"}},
	} {
		out, err := runCommandWithFlags(t, "text", tc.command...)
		require.NoError(t, err, strings.Join(tc.command, " "))

		for _, want := range tc.want {
			assert.Contains(t, out, want, strings.Join(tc.command, " "))
		}
	}

	out, err := runCommandWithFlags(t, "json", "tracoor", "count", "mainnet", "beacon_state")
	require.NoError(t, err)
	assert.JSONEq(t, `{"artifact":"beacon_state","count":351118}`, out, "--json prints the operation's result")
}
