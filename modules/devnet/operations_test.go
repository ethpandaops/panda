package devnet

import (
	"bytes"
	"context"
	"encoding/json"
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
		switch s.ID {
		case 30:
			group = s
		case 33:
			member = s
		}
	}

	assert.Equal(t, SpamoorSpammerListEntry{
		ID: 30, Name: "Fuzzing", Scenario: "group", IsGroup: true, CreatedAt: "2026-12-14T10:54:28Z", Description: group.Description,
		GroupConfig: &SpamoorGroupConfig{ThroughputMode: "shared", TotalThroughput: 10},
	}, group)
	assert.Equal(t, int64(30), member.GroupID)
	assert.Equal(t, &SpamoorMemberConfig{Weight: 1, Enabled: true, SortOrder: 2}, member.MemberConfig)
}

func TestSpamoorGetSpammerListRefusesAnswersItsTypeCannotHold(t *testing.T) {
	t.Parallel()

	op := generatedOperation(t, SpamoorGetSpammerList.ID)

	for name, answer := range map[string]operations.Media{
		"html":            {ContentType: "text/html", Body: bytes.NewReader([]byte("<html>login</html>"))},
		"json as text":    {ContentType: "text/plain", Body: bytes.NewReader([]byte(`[]`))},
		"object not list": {ContentType: "application/json", Body: bytes.NewReader([]byte(`{"error":"x"}`))},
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

func TestTypedOperationsTakeTheArgumentsTheSpecDeclares(t *testing.T) {
	t.Parallel()

	require.NotEmpty(t, typedOperations)

	for _, op := range Operations() {
		if _, typed := typedOperations[op.ID]; !typed {
			continue
		}

		assert.Equal(t, inferredArgs(op.Service, op.Spec), op.Args, op.ID)
		assert.Equal(t, inferredDefinition(op.Service, op.Spec).Summary, op.Summary, op.ID)
	}
}
