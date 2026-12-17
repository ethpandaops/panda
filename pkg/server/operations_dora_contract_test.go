package server

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

type recordedAnswer struct {
	status    int
	recording string
	body      []byte
}

type recordedRequests struct {
	mu   sync.Mutex
	urls []string
}

func (r *recordedRequests) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]string(nil), r.urls...)
}

func recordedUpstream(t *testing.T, answers map[string]recordedAnswer) (*httptest.Server, *recordedRequests) {
	t.Helper()

	requests := &recordedRequests{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.mu.Lock()
		requests.urls = append(requests.urls, r.Method+" "+r.URL.RequestURI())
		requests.mu.Unlock()

		answer, ok := answers[r.Method+" "+r.URL.Path]
		if !ok {
			http.NotFound(w, r)

			return
		}

		body := answer.body
		if body == nil {
			body = recorded(t, answer.recording)
		}

		w.Header().Set("Content-Type", "application/json")

		if answer.status != 0 {
			w.WriteHeader(answer.status)
		}

		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	return srv, requests
}

func withoutField(t *testing.T, recording string, path ...string) []byte {
	t.Helper()

	var answer map[string]any

	decoder := json.NewDecoder(bytes.NewReader(recorded(t, recording)))
	decoder.UseNumber()
	require.NoError(t, decoder.Decode(&answer))

	object := answer
	for _, key := range path[:len(path)-1] {
		next, ok := object[key].(map[string]any)
		require.True(t, ok, "%s has no object %s", recording, key)

		object = next
	}

	require.Contains(t, object, path[len(path)-1])
	delete(object, path[len(path)-1])

	data, err := json.Marshal(answer)
	require.NoError(t, err)

	return data
}

func executeTyped[R any](t *testing.T, svc *service, id string, args map[string]any) R {
	t.Helper()

	media, data, err := executeAsOperator(t, svc, id, args)
	require.NoError(t, err, id)
	assert.Equal(t, "application/json", media.ContentType, id)

	var result R

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	require.NoError(t, decoder.Decode(&result), "%s returns exactly its result type", id)

	return result
}

func TestDoraOperationsDecodeRecordedDoraAnswers(t *testing.T) {
	t.Parallel()

	unknownRoot := "0x" + strings.Repeat("00", 32)
	dora, requests := recordedUpstream(t, map[string]recordedAnswer{
		"GET /api/v1/network/overview":    {recording: "dora_network_overview_hoodi.json"},
		"GET /api/v1/validators":          {recording: "dora_validators_hoodi.json"},
		"GET /api/v1/slot/2000000":        {recording: "dora_slot_hoodi_2000000.json"},
		"GET /api/v1/slot/" + unknownRoot: {status: http.StatusNotFound, recording: "dora_slot_hoodi_unknown_root.json"},
		"GET /api/v1/epoch/100000":        {recording: "dora_epoch_hoodi_100000.json"},
	})
	svc := newDoraOperationService(dora.Client(), dora.URL)

	overview := executeTyped[operations.DoraNetworkOverview](t, svc, operations.DoraGetNetworkOverview.ID, map[string]any{"network": "testnet"})
	assert.Equal(t, "hoodi", overview.NetworkInfo.NetworkName)
	assert.Equal(t, uint64(144078), overview.CurrentEpoch)
	assert.Equal(t, uint64(144078*32), overview.CurrentEpochStartSlot)
	assert.Equal(t, uint64(144076*32), overview.FinalizedEpochStartSlot)
	assert.Equal(t, int64(144077), overview.Checkpoints.JustifiedEpoch)
	assert.Equal(t, uint64(1751517), overview.TotalValidatorCount)
	assert.Equal(t, "Phase0", overview.Forks[0].Name)
	require.NotNil(t, overview.Participation.Rate)
	assert.Equal(t, "attestation index incomplete; participation omitted", overview.Participation.Warning)
	assert.Equal(t, uint64(14562), overview.QueueStats.EnteringValidatorCount)
	assert.Empty(t, overview.DataQualityWarnings)

	validators := executeTyped[operations.DoraValidators](t, svc, operations.DoraGetValidators.ID, map[string]any{"network": "testnet", "limit": 3, "status": "active_ongoing"})
	assert.Equal(t, uint64(3), validators.Count)
	assert.Equal(t, uint64(1751517), validators.TotalCount)
	require.Len(t, validators.Validators, 3)
	assert.Equal(t, operations.DoraValidatorEntry{
		Index:                 1,
		Name:                  "ethpandaops",
		PublicKey:             "0x939143908dd85e009588e04044b9b3049ed903cad85f1f900fae294a7cc980d35763dd98adb011654244765894445876",
		Balance:               2039819424670,
		EffectiveBalance:      2039000000000,
		Status:                "Active",
		ActivationTime:        1742213400,
		WithdrawableEpoch:     math.MaxUint64,
		WithdrawalAddress:     "0x26c5f25a969bf63804701db7f16e931d91d17a32",
		WithdrawalCredentials: "0x02000000000000000000000026c5f25a969bf63804701db7f16e931d91d17a32",
		ValidatorLiveness:     3,
		ValidatorLivenessMax:  3,
	}, validators.Validators[1])

	slot := executeTyped[operations.DoraSlot](t, svc, operations.DoraGetSlot.ID, map[string]any{"network": "testnet", "slot_or_hash": "2000000"})
	assert.Equal(t, uint64(2000000), slot.Slot)
	assert.Equal(t, uint64(580525), slot.Proposer)
	assert.Equal(t, "Canonical", slot.Status)
	assert.Equal(t, "Besu 🐐 Teku temp-03 BU05TK1f", slot.GraffitiText)
	assert.Equal(t, uint64(21), slot.BlobCount)

	epoch := executeTyped[operations.DoraEpoch](t, svc, operations.DoraGetEpoch.ID, map[string]any{"network": "testnet", "epoch": "100000"})
	assert.Equal(t, uint64(100000), epoch.Epoch)
	assert.True(t, epoch.Finalized)
	assert.Equal(t, uint64(89), epoch.GlobalParticipationRate)
	assert.Equal(t, uint64(1205212), epoch.ValidatorsCount)

	_, _, err := executeAsOperator(t, svc, operations.DoraGetSlot.ID, map[string]any{"network": "testnet", "slot_or_hash": unknownRoot})
	assert.Equal(t, http.StatusNotFound, resultStatus(operations.Media{}, err))
	assert.Contains(t, err.Error(), "slot not found")

	assert.Contains(t, requests.all(), "GET /api/v1/validators?limit=3&status=active_ongoing")
}

func TestDoraGetEpochReadsDoraBeforeThePayloadCounts(t *testing.T) {
	t.Parallel()

	answer := withoutField(t, "dora_epoch_hoodi_100000.json", "data", "proposedpayloads")

	var older map[string]any
	require.NoError(t, json.Unmarshal(answer, &older))
	delete(older["data"].(map[string]any), "missedpayloads")

	answer, err := json.Marshal(older)
	require.NoError(t, err)

	dora, _ := recordedUpstream(t, map[string]recordedAnswer{"GET /api/v1/epoch/100000": {body: answer}})
	svc := newDoraOperationService(dora.Client(), dora.URL)

	epoch := executeTyped[operations.DoraEpoch](t, svc, operations.DoraGetEpoch.ID, map[string]any{"network": "testnet", "epoch": "100000"})
	assert.Equal(t, uint64(100000), epoch.Epoch)
	assert.Nil(t, epoch.ProposedPayloads, "Dora before v1.24.1 sends no payload counts")
	assert.Nil(t, epoch.MissedPayloads)
}

func TestDoraOperationsRefuseAnswersMissingAFieldDoraAlwaysSends(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		id, path, recording string
		args                map[string]any
		field               []string
	}{
		{operations.DoraGetNetworkOverview.ID, "/api/v1/network/overview", "dora_network_overview_hoodi.json", map[string]any{}, []string{"data", "current_epoch"}},
		{operations.DoraGetNetworkOverview.ID, "/api/v1/network/overview", "dora_network_overview_hoodi.json", map[string]any{}, []string{"data", "current_state", "slots_per_epoch"}},
		{operations.DoraGetValidators.ID, "/api/v1/validators", "dora_validators_hoodi.json", map[string]any{}, []string{"data", "total_count"}},
		{operations.DoraGetSlot.ID, "/api/v1/slot/2000000", "dora_slot_hoodi_2000000.json", map[string]any{"slot_or_hash": "2000000"}, []string{"data", "blockroot"}},
		{operations.DoraGetEpoch.ID, "/api/v1/epoch/100000", "dora_epoch_hoodi_100000.json", map[string]any{"epoch": "100000"}, []string{"data", "finalized"}},
	} {
		dora, _ := recordedUpstream(t, map[string]recordedAnswer{"GET " + tc.path: {body: withoutField(t, tc.recording, tc.field...)}})
		svc := newDoraOperationService(dora.Client(), dora.URL)

		tc.args["network"] = "testnet"
		_, _, err := executeAsOperator(t, svc, tc.id, tc.args)
		assert.Equal(t, http.StatusBadGateway, resultStatus(operations.Media{}, err), "%s without %v", tc.id, tc.field)
	}
}
