package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ethpandaops/forky/api/rest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

func TestForkyMetadataQueryMatchesSpec(t *testing.T) {
	t.Parallel()

	slot, epoch := uint64(7654321), uint64(239197)

	body, err := json.Marshal(forkyMetadataQuery(operations.ForkyFilterArgs{
		Network:         "testnet",
		Node:            "node-1",
		Slot:            &slot,
		Epoch:           &epoch,
		Labels:          []string{"reorg", "mainnet"},
		ConsensusClient: "lighthouse",
		EventSource:     "xatu_reorg_event",
		Before:          "2026-06-11T00:00:00Z",
		After:           "2026-06-10T00:00:00Z",
		Offset:          5,
		Limit:           10,
	}))
	require.NoError(t, err)

	var decoded rest.MetadataQuery
	require.NoError(t, decoded.UnmarshalJSON(body), "panda request body must decode as a spec MetadataQuery")
	require.NoError(t, decoded.Validate())

	filter := decoded.GetFilter().Value
	assert.Equal(t, "node-1", filter.GetNode().Value)
	assert.Equal(t, rest.Slot(7654321), filter.GetSlot().Value)
	assert.Equal(t, rest.Epoch(239197), filter.GetEpoch().Value)
	assert.Equal(t, []string{"reorg", "mainnet"}, filter.GetLabels())
	assert.Equal(t, "lighthouse", filter.GetConsensusClient().Value)
	assert.Equal(t, "xatu_reorg_event", filter.GetEventSource().Value)
	assert.Equal(t, time.Date(2026, 6, 11, 0, 0, 0, 0, time.UTC), filter.GetBefore().Value)
	assert.Equal(t, time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC), filter.GetAfter().Value)

	pagination := decoded.GetPagination().Value
	assert.Equal(t, 5, pagination.GetOffset().Value)
	assert.Equal(t, 10, pagination.GetLimit().Value)
}

func TestForkyMetadataQueryDefaultsMatchSpec(t *testing.T) {
	t.Parallel()

	body, err := json.Marshal(forkyMetadataQuery(operations.ForkyFilterArgs{Network: "testnet"}))
	require.NoError(t, err)

	var decoded rest.MetadataQuery
	require.NoError(t, decoded.UnmarshalJSON(body))
	require.NoError(t, decoded.Validate())

	filter := decoded.GetFilter().Value
	assert.False(t, filter.GetSlot().Set, "an unset slot filter is not slot 0")

	pagination := decoded.GetPagination().Value
	assert.Equal(t, 0, pagination.GetOffset().Value)
	assert.Equal(t, defaultForkyListLimit, pagination.GetLimit().Value)
}

func TestForkyOperationsDecodeRecordedForkyAnswers(t *testing.T) {
	t.Parallel()

	frameID := "868382b4-094d-4b52-974a-33024dd8d01d"
	forky, _ := recordedUpstream(t, map[string]recordedAnswer{
		"GET /api/v1/ethereum/now":      {recording: "forky_now_mainnet.json"},
		"GET /api/v1/ethereum/spec":     {recording: "forky_spec_mainnet.json"},
		"POST /api/v1/metadata":         {recording: "forky_metadata_frames_mainnet.json"},
		"POST /api/v1/metadata/nodes":   {recording: "forky_metadata_nodes_mainnet.json"},
		"POST /api/v1/metadata/slots":   {recording: "forky_metadata_slots_mainnet.json"},
		"POST /api/v1/metadata/epochs":  {recording: "forky_metadata_epochs_mainnet.json"},
		"POST /api/v1/metadata/labels":  {recording: "forky_metadata_labels_mainnet.json"},
		"GET /api/v1/frames/" + frameID: {recording: "forky_frame_mainnet_teku.json"},
	})
	svc := newForkyOperationService(forky.Client(), forky.URL)
	network := map[string]any{"network": "testnet"}

	assert.Equal(t, operations.ForkyNow{Slot: 15892972, Epoch: 496655},
		executeTyped[operations.ForkyNow](t, svc, operations.ForkyGetNow.ID, network))

	assert.Equal(t, operations.ForkySpec{NetworkName: "mainnet", Spec: operations.ForkyChainSpec{
		SecondsPerSlot: 12, SlotsPerEpoch: 32, GenesisTime: time.Date(2020, 12, 1, 12, 0, 23, 0, time.UTC),
	}}, executeTyped[operations.ForkySpec](t, svc, operations.ForkyGetSpec.ID, network))

	frames := executeTyped[operations.ForkyFrames](t, svc, operations.ForkyListFrames.ID, map[string]any{"network": "testnet", "after": "2026-12-16T00:00:00Z", "limit": 3})
	assert.Equal(t, uint64(521704), frames.Total)
	require.Len(t, frames.Frames, 3)
	assert.Equal(t, operations.ForkyFrameMetadata{
		ID:              "d8f39cbb-bd07-49ad-86ef-f86f0e9e3d66",
		Node:            "ethpandaops/mainnet/berlin-mainnet-lighthouse-nethermind-fcr-001",
		FetchedAt:       time.Date(2026, 12, 16, 0, 0, 2, 0, time.UTC),
		WallClockSlot:   15879598,
		WallClockEpoch:  496237,
		Labels:          []string{},
		ConsensusClient: "lighthouse",
		EventSource:     "xatu_polling",
	}, frames.Frames[0])

	nodes := executeTyped[operations.ForkyNodes](t, svc, operations.ForkyListNodes.ID, network)
	assert.Equal(t, uint64(13), nodes.Total)
	assert.Equal(t, "ethpandaops/mainnet/utility-mainnet-grandine-geth-001", nodes.Nodes[1])

	assert.Equal(t, operations.ForkySlots{Slots: []uint64{15879598, 15879599, 15879600}, Total: 13375},
		executeTyped[operations.ForkySlots](t, svc, operations.ForkyListSlots.ID, network))
	assert.Equal(t, operations.ForkyEpochs{Epochs: []uint64{496558, 496384, 496298}, Total: 419},
		executeTyped[operations.ForkyEpochs](t, svc, operations.ForkyListEpochs.ID, network))
	assert.Equal(t, operations.ForkyLabels{Labels: []string{}, Total: 0},
		executeTyped[operations.ForkyLabels](t, svc, operations.ForkyListLabels.ID, network))

	frame := executeTyped[operations.ForkyFrame](t, svc, operations.ForkyGetFrame.ID, map[string]any{"network": "testnet", "frame_id": frameID})
	assert.Equal(t, frameID, frame.Metadata.ID)
	assert.Equal(t, "teku", frame.Metadata.ConsensusClient)
	assert.Equal(t, operations.ForkyCheckpoint{Epoch: "496236", Root: "0x33795183982429cc1df01255b1bc0ad794a6d47e6fb5cb2f24fe87e56f18da5f"}, frame.Data.JustifiedCheckpoint)
	require.Len(t, frame.Data.ForkChoiceNodes, 334)

	node := frame.Data.ForkChoiceNodes[0]
	assert.Equal(t, "15879264", node.Slot)
	assert.Equal(t, "44195285000000000", node.Weight)
	assert.Equal(t, "full", node.PayloadStatus)
	assert.Equal(t, "pending", node.ParentPayloadStatus)
	assert.JSONEq(t, `"0xfd0990486082bc1f3c7c3b15ab152b1bfd29410ac5059308bf18423cc376135f"`, string(node.ExtraData["state_root"]), "client-specific values pass through")
}

func TestForkyFramesKeepTheNullsClientsSendInExtraData(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		client, frameID, recording string
		nodes                      int
		nullKeys                   []string
	}{
		{"lighthouse", "4b0974ff-6eec-41af-ad4f-233509e54cf6", "forky_frame_hoodi_lighthouse.json", 166, []string{"best_child", "best_descendant"}},
		{"lodestar", "53d4152d-48b9-41f7-b99c-2305f4c8e313", "forky_frame_hoodi_lodestar.json", 244, []string{"gas_limit"}},
	} {
		t.Run(tc.client, func(t *testing.T) {
			t.Parallel()

			forky, _ := recordedUpstream(t, map[string]recordedAnswer{"GET /api/v1/frames/" + tc.frameID: {recording: tc.recording}})
			svc := newForkyOperationService(forky.Client(), forky.URL)

			frame := executeTyped[operations.ForkyFrame](t, svc, operations.ForkyGetFrame.ID, map[string]any{"network": "testnet", "frame_id": tc.frameID})
			assert.Equal(t, tc.client, frame.Metadata.ConsensusClient)
			require.Len(t, frame.Data.ForkChoiceNodes, tc.nodes)

			for _, key := range tc.nullKeys {
				value, present := frame.Data.ForkChoiceNodes[0].ExtraData[key]
				assert.True(t, present, key)
				assert.JSONEq(t, "null", string(value), key)
			}
		})
	}
}

func TestForkyOperationsRefuseAnswersMissingAFieldTheSpecRequires(t *testing.T) {
	t.Parallel()

	frameID := "868382b4-094d-4b52-974a-33024dd8d01d"

	for _, tc := range []struct {
		id, route, recording string
		args                 map[string]any
		field                []string
	}{
		{operations.ForkyGetNow.ID, "GET /api/v1/ethereum/now", "forky_now_mainnet.json", map[string]any{}, []string{"data", "epoch"}},
		{operations.ForkyGetSpec.ID, "GET /api/v1/ethereum/spec", "forky_spec_mainnet.json", map[string]any{}, []string{"data", "spec", "genesis_time"}},
		{operations.ForkyListFrames.ID, "POST /api/v1/metadata", "forky_metadata_frames_mainnet.json", map[string]any{}, []string{"data", "pagination"}},
		{operations.ForkyListNodes.ID, "POST /api/v1/metadata/nodes", "forky_metadata_nodes_mainnet.json", map[string]any{}, []string{"data", "nodes"}},
		{operations.ForkyGetFrame.ID, "GET /api/v1/frames/" + frameID, "forky_frame_mainnet_teku.json", map[string]any{"frame_id": frameID}, []string{"data", "frame", "data", "finalized_checkpoint"}},
		{operations.ForkyGetFrame.ID, "GET /api/v1/frames/" + frameID, "forky_frame_mainnet_teku.json", map[string]any{"frame_id": frameID}, []string{"data", "frame", "metadata", "wall_clock_slot"}},
	} {
		forky, _ := recordedUpstream(t, map[string]recordedAnswer{tc.route: {body: withoutField(t, tc.recording, tc.field...)}})
		svc := newForkyOperationService(forky.Client(), forky.URL)

		tc.args["network"] = "testnet"
		_, _, err := executeAsOperator(t, svc, tc.id, tc.args)
		assert.Equal(t, http.StatusBadGateway, resultStatus(operations.Media{}, err), "%s without %v", tc.id, tc.field)
	}
}

func TestForkyListingsDecodeWhatForkysOwnTypesEncode(t *testing.T) {
	t.Parallel()

	listing := rest.ListMetadataOK{Data: rest.ListMetadataOKData{
		Frames: []rest.FrameMetadata{{
			ID:              "0d2855c9-cf83-4b0a-9d83-041f25d39bd5",
			Node:            "node-1",
			FetchedAt:       time.Date(2026, 6, 11, 0, 0, 0, 0, time.UTC),
			WallClockSlot:   rest.Slot(7654321),
			WallClockEpoch:  rest.Epoch(239197),
			Labels:          []string{"reorg"},
			ConsensusClient: "lighthouse",
			EventSource:     "xatu_reorg_event",
		}},
		Pagination: rest.PaginationResponse{Total: 42},
	}}

	answer, err := listing.MarshalJSON()
	require.NoError(t, err)

	forky, _ := recordedUpstream(t, map[string]recordedAnswer{"POST /api/v1/metadata": {body: answer}})
	svc := newForkyOperationService(forky.Client(), forky.URL)

	assert.Equal(t, operations.ForkyFrames{Total: 42, Frames: []operations.ForkyFrameMetadata{{
		ID:              "0d2855c9-cf83-4b0a-9d83-041f25d39bd5",
		Node:            "node-1",
		FetchedAt:       time.Date(2026, 6, 11, 0, 0, 0, 0, time.UTC),
		WallClockSlot:   7654321,
		WallClockEpoch:  239197,
		Labels:          []string{"reorg"},
		ConsensusClient: "lighthouse",
		EventSource:     "xatu_reorg_event",
	}}}, executeTyped[operations.ForkyFrames](t, svc, operations.ForkyListFrames.ID, map[string]any{"network": "testnet"}))
}
