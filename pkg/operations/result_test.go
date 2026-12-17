package operations_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

type durations struct {
	Runs []struct {
		ID string `json:"id" required:"true"`
	} `json:"runs" required:"true"`
}

func TestDecodeResultChecksTheValuesOfAMap(t *testing.T) {
	t.Parallel()

	for name, answer := range map[string]string{
		"value of another shape":         `{"test-a":{"runs":[]},"test-b":{"durations":[]}}`,
		"value missing a required field": `{"test-a":{"runs":[{"name":"x"}]}}`,
		"null value":                     `{"test-a":null}`,
	} {
		_, err := operations.DecodeResult[map[string]durations]([]byte(answer))
		assert.Error(t, err, name)
	}

	got, err := operations.DecodeResult[map[string]durations]([]byte(`{"test-a":{"runs":[{"id":"r1"}]},"test-b":{"runs":[]}}`))
	require.NoError(t, err)
	assert.Equal(t, "r1", got["test-a"].Runs[0].ID)
	assert.Empty(t, got["test-b"].Runs)

	free, err := operations.DecodeResult[map[string]any]([]byte(`{"a":null,"b":{"c":1}}`))
	require.NoError(t, err, "a free-form object may hold null")
	assert.Nil(t, free["a"])
}

func TestDecodeResultKeepsEveryDigitAndRefusesTrailingData(t *testing.T) {
	t.Parallel()

	got, err := operations.DecodeResult[struct {
		Detail map[string]any `json:"detail"`
	}]([]byte(`{"detail":{"slot":18446744073709551615}}`))
	require.NoError(t, err)

	encoded, err := json.Marshal(got)
	require.NoError(t, err)
	assert.Equal(t, `{"detail":{"slot":18446744073709551615}}`, string(encoded))

	_, err = operations.DecodeResult[durations]([]byte(`{"runs":[]} {"runs":[]}`))
	assert.Error(t, err, "an answer with a second JSON value is not one result")
}
