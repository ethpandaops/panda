package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

func TestWorkflowCommandsCallTheWorkflowOperations(t *testing.T) {
	calls := operationServer(t, map[string]operationAnswer{
		operations.WorkflowsList.ID: {contentType: "application/json", body: `{"workflows":[{"id":"deploy","repository":"example/app","workflow":"deploy.yml","ref":"main",
			"inputs":[{"name":"mode","required":true,"enum":["fast","full"],"max_length":0}]}]}`},
		operations.WorkflowsDispatch.ID:  {contentType: "application/json", body: `{"workflow_url":"https://github.com/example/app/actions/workflows/deploy.yml","run_id":42,"run_url":"https://github.com/example/app/actions/runs/42"}`},
		operations.WorkflowsRunStatus.ID: {contentType: "application/json", body: `{"run_id":42,"status":"completed","conclusion":"success","html_url":"https://github.com/example/app/actions/runs/42"}`},
	})

	out, err := runCommand(t, "text", "workflow", "list")
	require.NoError(t, err)
	assert.Contains(t, out, "deploy  example/app/deploy.yml@main\n  --input mode  one of fast, full; required")

	t.Cleanup(func() { workflowInputs = nil })

	out, err = runCommand(t, "text", "workflow", "run", "deploy", "--input", "mode=full")
	require.NoError(t, err)
	assert.Contains(t, out, "run: 42 (panda workflow status deploy 42)")

	out, err = runCommand(t, "text", "workflow", "status", "deploy", "42")
	require.NoError(t, err)
	assert.Equal(t, "run=42 status=completed conclusion=success url=https://github.com/example/app/actions/runs/42\n", out)

	assert.Equal(t, []recordedOperation{
		{id: "workflows.list", args: map[string]any{}},
		{id: "workflows.dispatch", args: map[string]any{"workflow": "deploy", "inputs": map[string]any{"mode": "full"}}},
		{id: "workflows.run_status", args: map[string]any{"workflow": "deploy", "run_id": float64(42)}},
	}, *calls)

	_, err = runCommand(t, "text", "workflow", "status", "deploy", "latest")
	require.Error(t, err)
	assert.Len(t, *calls, 3, "an invalid run id never reaches the server")
}
