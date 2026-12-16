package serviceapi

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testOperation = Operation{
	Command: "update-run",
	ID:      "svc.update_run",
	Method:  "POST",
	Path:    "/api/v1/runs/{runId}/tasks/{taskIndex}",
	Params: []Param{
		{Name: "run_id", Wire: "runId", In: InPath, Type: "string", Required: true},
		{Name: "task_index", Wire: "taskIndex", In: InPath, Type: "integer", Required: true},
		{Name: "hosts", Wire: "host", In: InQuery, Type: "array", Items: "integer"},
		{Name: "dry_run", Wire: "dryRun", In: InQuery, Type: "boolean"},
		{Name: "reason", Wire: "reason", In: InBody, Type: "string", Required: true},
		{Name: "policy", Wire: "policy", In: InBody, Type: "string", Enum: []string{"", "auto", "manual"}},
		{Name: "max_wallets", Wire: "maxWallets", In: InBody, Type: "integer"},
		{Name: "config", Wire: "config", In: InBody, Type: "object"},
	},
	BodyRequired: true,
}

func TestRequestPlacesEachArgumentWhereTheSpecSays(t *testing.T) {
	req, err := testOperation.Request(map[string]any{
		NetworkArg:    "devnet-1",
		"run_id":      "r 1",
		"task_index":  float64(3),
		"hosts":       []any{float64(7), "8"},
		"dry_run":     "true",
		"reason":      "roll it",
		"policy":      "manual",
		"max_wallets": "12",
		"config":      map[string]any{"seed": "x"},
	})
	require.NoError(t, err)

	assert.Equal(t, "POST", req.Method)
	assert.Equal(t, "/api/v1/runs/r%201/tasks/3", req.Path)
	assert.Equal(t, url.Values{"host": {"7", "8"}, "dryRun": {"true"}}, req.Query)
	assert.JSONEq(t, `{"reason":"roll it","policy":"manual","maxWallets":12,"config":{"seed":"x"}}`, string(req.Body))
}

func TestRequestAcceptsAnEmptyEnumValue(t *testing.T) {
	req, err := testOperation.Request(map[string]any{"run_id": "r1", "task_index": 3, "reason": "back to the default", "policy": ""})
	require.NoError(t, err)
	assert.JSONEq(t, `{"reason":"back to the default","policy":""}`, string(req.Body))
}

func TestRequestSendsAnEmptyRequiredBody(t *testing.T) {
	op := Operation{ID: "svc.refresh", Method: "POST", Path: "/api/v1/refresh", BodyRequired: true,
		Params: []Param{{Name: "reason", Wire: "reason", In: InBody, Type: "string"}}}

	req, err := op.Request(map[string]any{NetworkArg: "devnet-1"})
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(req.Body))

	op.BodyRequired = false
	req, err = op.Request(map[string]any{NetworkArg: "devnet-1"})
	require.NoError(t, err)
	assert.Nil(t, req.Body)
}

func TestRequestSendsAWholeJSONBody(t *testing.T) {
	op := Operation{ID: "svc.import", Method: "POST", Path: "/api/v1/import",
		Params: []Param{{Name: "body", Wire: "body", In: InJSON, Type: "array", Items: "string", Required: true}}}

	req, err := op.Request(map[string]any{"body": []any{"a", "b"}})
	require.NoError(t, err)
	assert.JSONEq(t, `["a","b"]`, string(req.Body))
}

func TestRequestRejectsBadArguments(t *testing.T) {
	valid := func() map[string]any {
		return map[string]any{"run_id": "r1", "task_index": 3, "reason": "why"}
	}

	for name, tc := range map[string]struct {
		change func(map[string]any)
		want   string
	}{
		"missing required body field":  {func(a map[string]any) { delete(a, "reason") }, `"reason" is required`},
		"missing path parameter":       {func(a map[string]any) { delete(a, "run_id") }, `"run_id" is required`},
		"unknown argument":             {func(a map[string]any) { a["force"] = true }, `unknown argument "force"`},
		"fractional integer":           {func(a map[string]any) { a["task_index"] = 3.5 }, "must be an integer"},
		"value outside the enum":       {func(a map[string]any) { a["policy"] = "sometimes" }, `must be one of "", "auto", "manual"`},
		"path traversal":               {func(a map[string]any) { a["run_id"] = ".." }, "single path segment"},
		"slash in a path segment":      {func(a map[string]any) { a["run_id"] = "a/b" }, "single path segment"},
		"object as a string":           {func(a map[string]any) { a["config"] = "seed=x" }, "must be an object"},
		"array item of the wrong type": {func(a map[string]any) { a["hosts"] = []any{"seven"} }, "must be an integer"},
	} {
		t.Run(name, func(t *testing.T) {
			args := valid()
			tc.change(args)

			_, err := testOperation.Request(args)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestFlagAvoidsGlobalFlags(t *testing.T) {
	assert.Equal(t, "body-config", Param{Name: "config", In: InBody}.Flag())
	assert.Equal(t, "query-output", Param{Name: "output", In: InQuery}.Flag())
	assert.Equal(t, "max-wallets", Param{Name: "max_wallets", In: InBody}.Flag())
}

func TestUsageNamesPositionalsAndRequiredFlags(t *testing.T) {
	assert.Equal(t, "panda svc <network> update-run <run-id> <task-index> --reason <reason>", testOperation.Usage("svc"))
}

func TestStreamingPath(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/v1/events": true, "/api/spammer/1/logs/stream": true, "/api/v1/events/rollouts": true,
		"/api/v1/rollouts": false, "/api/v1/eventsummary": false,
	} {
		assert.Equal(t, want, StreamingPath(path), path)
	}
}
