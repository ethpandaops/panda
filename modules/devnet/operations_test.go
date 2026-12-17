package devnet

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
	"github.com/ethpandaops/panda/pkg/operations"
)

func generatedOperation(t *testing.T, id string) GeneratedOperation {
	t.Helper()

	for _, op := range Operations() {
		if op.ID == id {
			return op
		}
	}

	t.Fatalf("no generated operation %s", id)

	return GeneratedOperation{}
}

func TestSpamoorGetSpammerListDecodesARecordedSpammerList(t *testing.T) {
	t.Parallel()

	recorded, err := os.ReadFile("testdata/spamoor_spammers_hegota-devnet-0.json")
	require.NoError(t, err)

	var strict []SpamoorSpammerListEntry

	decoder := json.NewDecoder(bytes.NewReader(recorded))
	decoder.DisallowUnknownFields()
	require.NoError(t, decoder.Decode(&strict), "every field spamoor answered with is in the generated result type")

	var sent []string

	op := generatedOperation(t, SpamoorGetSpammerList.ID)
	binding := op.Bind(func(_ context.Context, network, service string, req serviceapi.Request) (operations.Media, error) {
		sent = append(sent, network+" "+service+" "+req.Method+" "+req.Path)

		return operations.Media{ContentType: "application/json; charset=utf-8", Body: bytes.NewReader(recorded)}, nil
	})

	registry, err := operations.NewRegistry([]operations.Definition{op.Definition}, []operations.Binding{binding})
	require.NoError(t, err)

	media, err := registry.Execute(context.Background(), op.ID, operations.Body(`{"args":{"network":"hegota-devnet-0"}}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"hegota-devnet-0 spamoor GET /api/spammers"}, sent)
	assert.Equal(t, "application/json", media.ContentType)

	var spammers []SpamoorSpammerListEntry
	require.NoError(t, json.NewDecoder(media.Body).Decode(&spammers))
	require.Len(t, spammers, 29)
	assert.Equal(t, strict, spammers)

	var group, member SpamoorSpammerListEntry

	for _, s := range spammers {
		switch *s.ID {
		case 30:
			group = s
		case 33:
			member = s
		}
	}

	assert.Equal(t, SpamoorSpammerListEntry{
		ID: ptr[int64](30), Name: ptr("Fuzzing"), Scenario: ptr("group"), Status: ptr[int64](0), IsGroup: ptr(true), GroupID: ptr[int64](0),
		CreatedAt: ptr("2026-12-14T10:54:28Z"), Description: group.Description,
		GroupConfig: &SpamoorGroupConfig{
			ThroughputMode: ptr("shared"), TotalThroughput: ptr[int64](10), TotalCount: ptr[int64](0), TotalMaxPending: ptr[int64](0),
			AutoRestartFailed: ptr(false), AutoRestartCooldown: ptr[int64](0),
		},
	}, group)
	assert.Equal(t, int64(30), *member.GroupID)
	assert.Equal(t, &SpamoorMemberConfig{Weight: ptr[int64](1), Enabled: ptr(true), SortOrder: ptr[int64](2)}, member.MemberConfig)
	assert.Nil(t, member.GroupConfig, "a field the answer leaves out stays unset instead of becoming zero")
}

func ptr[T any](v T) *T { return &v }

func TestSpamoorGetSpammerListRefusesAnswersItsTypeCannotHold(t *testing.T) {
	t.Parallel()

	op := generatedOperation(t, SpamoorGetSpammerList.ID)

	for name, answer := range map[string]operations.Media{
		"html":            {ContentType: "text/html", Body: bytes.NewReader([]byte("<html>login</html>"))},
		"json as text":    {ContentType: "text/plain", Body: bytes.NewReader([]byte(`[]`))},
		"object not list": {ContentType: "application/json", Body: bytes.NewReader([]byte(`{"error":"x"}`))},
		"null":            {ContentType: "application/json", Body: bytes.NewReader([]byte(`null`))},
		"null entry":      {ContentType: "application/json", Body: bytes.NewReader([]byte(`[{"id":1},null]`))},
		"empty entry":     {ContentType: "application/json", Body: bytes.NewReader([]byte(`[{}]`))},
		"empty nested":    {ContentType: "application/json", Body: bytes.NewReader([]byte(`[{"id":1,"group_config":{}}]`))},
		"other objects":   {ContentType: "application/json", Body: bytes.NewReader([]byte(`[{"error":"x","code":3}]`))},
		"other nested":    {ContentType: "application/json", Body: bytes.NewReader([]byte(`[{"id":1,"group_config":{"message":"x"}}]`))},
	} {
		binding := op.Bind(func(context.Context, string, string, serviceapi.Request) (operations.Media, error) {
			return answer, nil
		})
		registry, err := operations.NewRegistry([]operations.Definition{op.Definition}, []operations.Binding{binding})
		require.NoError(t, err)

		_, err = registry.Execute(context.Background(), op.ID, operations.Body(`{"args":{"network":"hegota-devnet-0"}}`))

		var failed *operations.Error
		require.ErrorAs(t, err, &failed, name)
		assert.Equal(t, http.StatusBadGateway, failed.Status, name)
	}
}

func TestGeneratedOperationsTakeTheArgumentsTheSpecDeclares(t *testing.T) {
	t.Parallel()

	require.Len(t, typedOperations, len(Operations()))

	for _, op := range Operations() {
		args := []operations.Arg{{Name: serviceapi.NetworkArg, Type: "string", Required: true, Description: serviceapi.NetworkDescription(op.Service.Name)}}
		for _, p := range op.Spec.Params {
			args = append(args, operations.Arg{Name: p.Name, Type: p.Type, Required: p.Required, Description: p.Description, Enum: p.Enum})
		}

		assert.Equal(t, args, op.Args, op.ID)
		assert.Equal(t, op.Spec.ID, op.ID)
		assert.Equal(t, serviceapi.Summary(op.Service, op.Spec), op.Summary, op.ID)
		assert.Equal(t, operations.NeedsFeature(op.Service.Name), op.Needs, op.ID)
		assert.True(t, op.Agent, op.ID)

		if op.Spec.Trigger() {
			assert.Equal(t, operations.Trigger, op.Effect, "%s changes something, so it is a trigger", op.ID)
		}
	}
}

type cancelArgs struct {
	Network string `json:"network" required:"true"`
	RunID   string `json:"run_id" required:"true"`
}

type cancelResult struct {
	RunID  string  `json:"run_id" required:"true"`
	Status *string `json:"status,omitempty"`
}

func TestATypedTriggerThatRanReturnsWhatItCanReadOfItsAnswer(t *testing.T) {
	t.Parallel()

	trigger := &operations.Operation[cancelArgs, cancelResult]{Definition: operations.Definition{
		ID: "svc.cancel_run", Summary: "Cancel a run", Effect: operations.Trigger, Needs: operations.NeedsFeature("svc"),
	}}
	read := &operations.Operation[cancelArgs, cancelResult]{Definition: trigger.Definition}
	read.Effect = operations.Read
	spec := serviceapi.Operation{ID: trigger.ID, Method: http.MethodPost, Path: "/api/runs/{run_id}/cancel", Params: []serviceapi.Param{
		{Name: "run_id", Wire: "run_id", In: serviceapi.InPath, Type: "string", Required: true},
	}}

	run := func(op *operations.Operation[cancelArgs, cancelResult], answer string) (operations.Media, string, *operations.Error, int) {
		sent := 0
		binding := typed(op).bind(serviceapi.Service{Name: "svc"}, spec, func(context.Context, string, string, serviceapi.Request) (operations.Media, error) {
			sent++

			return operations.Media{ContentType: "application/json", Body: bytes.NewReader([]byte(answer))}, nil
		})

		registry, err := operations.NewRegistry([]operations.Definition{op.Definition}, []operations.Binding{binding})
		require.NoError(t, err)

		media, err := registry.Execute(context.Background(), op.ID, operations.Body(`{"args":{"network":"devnet-a","run_id":"7"}}`))

		var failed *operations.Error
		if err != nil {
			require.ErrorAs(t, err, &failed)

			return media, "", failed, sent
		}

		body, err := io.ReadAll(media.Body)
		require.NoError(t, err)

		return media, string(body), nil, sent
	}

	media, body, failed, sent := run(trigger, `{"status":"cancelled"}`)
	require.Nil(t, failed, "the trigger ran, so an answer without the required run_id is still its result")
	assert.Equal(t, 1, sent)
	assert.JSONEq(t, `{"run_id":"","status":"cancelled"}`, body)
	assert.Contains(t, media.Header.Get(operations.NoteHeader), "svc.cancel_run ran, but its answer does not fit its result")

	_, _, asRead, _ := run(read, `{"status":"cancelled"}`)
	require.NotNil(t, asRead, "a read refuses the same answer")
	assert.Equal(t, http.StatusBadGateway, asRead.Status)

	_, _, failed, _ = run(trigger, `["not", "an", "object"]`)
	require.NotNil(t, failed, "an answer that is not even an object is a failure")
	assert.Equal(t, http.StatusBadGateway, failed.Status)
	assert.Contains(t, failed.Error(), "svc.cancel_run ran: svc accepted the request")

	media, body, failed, _ = run(trigger, `{"run_id":"7","status":"cancelled"}`)
	require.Nil(t, failed)
	assert.JSONEq(t, `{"run_id":"7","status":"cancelled"}`, body)
	assert.Empty(t, media.Header.Get(operations.NoteHeader))
}

func TestATypedOperationWithoutAJSONResultPassesTheAnswerThrough(t *testing.T) {
	t.Parallel()

	op := &operations.Operation[cancelArgs, operations.Media]{Definition: operations.Definition{
		ID: "svc.cancel_run", Summary: "Cancel a run", Effect: operations.Trigger, Needs: operations.NeedsFeature("svc"),
	}}
	spec := serviceapi.Operation{ID: op.ID, Method: http.MethodPost, Path: "/api/runs/{run_id}/cancel", Params: []serviceapi.Param{
		{Name: "run_id", Wire: "run_id", In: serviceapi.InPath, Type: "string", Required: true},
	}}

	var sent serviceapi.Request

	binding := typed(op).bind(serviceapi.Service{Name: "svc"}, spec, func(_ context.Context, _, _ string, req serviceapi.Request) (operations.Media, error) {
		sent = req

		return operations.Media{Status: http.StatusAccepted, ContentType: "text/plain", Body: bytes.NewReader([]byte("cancelling"))}, nil
	})

	registry, err := operations.NewRegistry([]operations.Definition{op.Definition}, []operations.Binding{binding})
	require.NoError(t, err)

	media, err := registry.Execute(context.Background(), op.ID, operations.Body(`{"args":{"network":"devnet-a","run_id":"7"}}`))
	require.NoError(t, err)

	body, err := io.ReadAll(media.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusAccepted, media.Status)
	assert.Equal(t, "text/plain", media.ContentType)
	assert.Equal(t, "cancelling", string(body))
	assert.Equal(t, "/api/runs/7/cancel", sent.Path)
}

func TestEmptyObjectsAndListsReachTheServiceAndComeBack(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		id, args, sent string
	}{
		{UpgradoorUpdateSettings.ID, `{"network":"devnet-a","policy_kinds":{}}`, `{"policyKinds":{}}`},
		{UpgradoorUpdateHostGroupSettings.ID, `{"network":"devnet-a","group":"g","action_policies":{}}`, `{"actionPolicies":{}}`},
		{SpamoorUpdateClientGroup.ID, `{"network":"devnet-a","index":1,"groups":[]}`, `{"groups":[]}`},
	} {
		var sent []byte

		op := generatedOperation(t, tc.id)
		binding := op.Bind(func(_ context.Context, _, _ string, req serviceapi.Request) (operations.Media, error) {
			sent = req.Body

			return operations.Media{}, operations.NewError(http.StatusTeapot, "stop after the request")
		})

		registry, err := operations.NewRegistry([]operations.Definition{op.Definition}, []operations.Binding{binding})
		require.NoError(t, err)

		_, _ = registry.Execute(context.Background(), op.ID, operations.Body(`{"args":`+tc.args+`}`))
		assert.JSONEq(t, tc.sent, string(sent), tc.id)
	}

	op := generatedOperation(t, AssertoorGetTestRuns.ID)
	binding := op.Bind(func(context.Context, string, string, serviceapi.Request) (operations.Media, error) {
		return operations.Media{ContentType: "application/json", Body: bytes.NewReader([]byte(`{"status":"OK","data":[]}`))}, nil
	})

	registry, err := operations.NewRegistry([]operations.Definition{op.Definition}, []operations.Binding{binding})
	require.NoError(t, err)

	media, err := registry.Execute(context.Background(), op.ID, operations.Body(`{"args":{"network":"devnet-a"}}`))
	require.NoError(t, err)

	result, err := io.ReadAll(media.Body)
	require.NoError(t, err)
	assert.JSONEq(t, `{"status":"OK","data":[]}`, string(result))
}

func TestAssertoorNetworkStatusKeepsTheSlotAssertoorSendsBeforeGenesis(t *testing.T) {
	t.Parallel()

	answer := `{"status":"OK","data":{"network_name":"testnet","genesis_time":1797247200,"current_slot":18446744073709551615,"current_epoch":576460752303423487,"head_slot":0}}`

	op := generatedOperation(t, AssertoorGetNetworkStatus.ID)
	binding := op.Bind(func(context.Context, string, string, serviceapi.Request) (operations.Media, error) {
		return operations.Media{ContentType: "application/json", Body: bytes.NewReader([]byte(answer))}, nil
	})

	registry, err := operations.NewRegistry([]operations.Definition{op.Definition}, []operations.Binding{binding})
	require.NoError(t, err)

	media, err := registry.Execute(context.Background(), op.ID, operations.Body(`{"args":{"network":"devnet-a"}}`))
	require.NoError(t, err)

	result, err := io.ReadAll(media.Body)
	require.NoError(t, err)
	assert.Contains(t, string(result), `"current_slot":18446744073709551615`)
}

func TestUpgradoorGetHostKeepsTheStatusFilesOfV0010(t *testing.T) {
	t.Parallel()

	recorded, err := os.ReadFile("testdata/recorded/upgradoor.get_host.json")
	require.NoError(t, err)

	var rec struct {
		Body map[string]json.RawMessage `json:"body"`
	}
	require.NoError(t, json.Unmarshal(recorded, &rec))

	statusFiles := `[{"name":"sync","content":{"head":42},"modTime":"2026-12-17T10:00:00Z"},{"name":"broken","modTime":"0001-01-01T00:00:00Z","error":"not a regular file"}]`
	rec.Body["statusFiles"] = json.RawMessage(statusFiles)

	answer, err := json.Marshal(rec.Body)
	require.NoError(t, err)

	op := generatedOperation(t, UpgradoorGetHost.ID)
	binding := op.Bind(func(context.Context, string, string, serviceapi.Request) (operations.Media, error) {
		return operations.Media{ContentType: "application/json", Body: bytes.NewReader(answer)}, nil
	})

	registry, err := operations.NewRegistry([]operations.Definition{op.Definition}, []operations.Binding{binding})
	require.NoError(t, err)

	media, err := registry.Execute(context.Background(), op.ID, operations.Body(`{"args":{"network":"devnet-a","name":"host-1"}}`))
	require.NoError(t, err)

	var result struct {
		StatusFiles json.RawMessage `json:"statusFiles"`
	}
	require.NoError(t, json.NewDecoder(media.Body).Decode(&result))
	assert.JSONEq(t, statusFiles, string(result.StatusFiles))
}
