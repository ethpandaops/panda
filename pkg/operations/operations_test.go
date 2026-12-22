package operations

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testArgs struct {
	Name  string         `json:"name" required:"true" pattern:"^[a-z]+$" description:"a name"`
	Kind  string         `json:"kind,omitempty" enum:"a,b"`
	Count uint64         `json:"count,omitempty"`
	Extra map[string]any `json:"extra,omitempty" flag:"with"`
	Step  string         `json:"step,omitempty"`
}

type testResult struct {
	At    time.Time         `json:"at"`
	Items []testItem        `json:"items,omitempty"`
	By    map[string]uint64 `json:"by"`
}

type testItem struct {
	ID    int  `json:"id"`
	Ready bool `json:"ready"`
}

func testOperation() *Operation[testArgs, testResult] {
	kept := declared
	defer func() { declared = kept }()

	return New[testArgs, testResult](Definition{ID: "test.run", Summary: "Run", Effect: Read})
}

func TestADefinitionDescribesItsArgumentsAndResult(t *testing.T) {
	def := testOperation().Definition

	require.Len(t, def.Args, 5)
	assert.Equal(t, "a name", def.Args[0].Description)
	assert.True(t, def.Args[0].Positional, "a required argument is positional")
	assert.Equal(t, []string{"a", "b"}, def.Args[1].Enum)
	assert.Equal(t, "integer", def.Args[2].Type)
	assert.Equal(t, "with", def.Args[3].Flag)
	assert.Equal(t, "{at: RFC 3339 time, items?: [{id: integer, ready: boolean}], by: {[key]: integer}}", def.Returns)
}

func TestTheRegistryChecksArgumentsBeforeTheExecutorRuns(t *testing.T) {
	op := testOperation()

	var got []testArgs

	registry, err := NewRegistry([]Definition{op.Definition}, []Binding{Bind(op, func(_ context.Context, args testArgs) (testResult, error) {
		got = append(got, args)

		return testResult{}, nil
	})})
	require.NoError(t, err)

	for args, reason := range map[string]string{
		`{}`:                                "name is required",
		`{"name":null}`:                     "name is required",
		`{"name":"UP"}`:                     "must match",
		`{"name":"up","kind":"c"}`:          "must be one of a, b",
		`{"name":"up","count":-1}`:          "count must be a non-negative integer",
		`{"name":"up","Kind":"a"}`:          `unknown argument "Kind"`,
		`{"name":"UP","name":null}`:         "name is required",
		`{"name":"up","kind":"c","kind":1}`: "kind must be a string",
		`{"name":"up","count":25.9}`:        "count must be an integer, got 25.9",
		`{"name":"up","count":1` + strings.Repeat("0", 1_000_000) + `e-1000000}`: "longer than 64 characters",
		`{"name":"up","count":true}`: "count must be a non-negative integer",
		`[]`:                         "args must be an object",
	} {
		_, err := registry.Execute(context.Background(), op.ID, json.RawMessage(args))
		assert.ErrorContains(t, err, reason, args)
	}

	require.Empty(t, got, "a refused call ran")

	_, err = registry.Execute(context.Background(), op.ID, json.RawMessage(`{"name":"up","count":18446744073709551615,"extra":{"n":9007199254740993},"kind":"c","kind":null}`))
	require.NoError(t, err)
	assert.Equal(t, []testArgs{{Name: "up", Count: 18446744073709551615, Extra: map[string]any{"n": json.Number("9007199254740993")}}}, got,
		"numbers keep every digit, and the executor sees the value that was checked")
}

func TestTheRegistryNeedsExactlyOneBindingPerOperation(t *testing.T) {
	op := testOperation()
	bound := BindArgs(op.Definition, func(context.Context, json.RawMessage) (Media, error) { return Media{}, nil })
	orphan := BindArgs(Definition{ID: "test.other"}, nil)

	for want, bindings := range map[error][]Binding{
		ErrMissingBinding:   nil,
		ErrDuplicateBinding: {bound, bound},
		ErrOrphanBinding:    {bound, orphan},
	} {
		_, err := NewRegistry([]Definition{op.Definition}, bindings)
		assert.ErrorIs(t, err, want)
	}

	_, err := NewRegistry([]Definition{{ID: "noeffect", Summary: "x"}}, []Binding{BindArgs(Definition{ID: "noeffect"}, nil)})
	assert.ErrorIs(t, err, ErrInvalidDefinition)
}
