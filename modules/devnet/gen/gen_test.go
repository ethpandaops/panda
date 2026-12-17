package main

import (
	"go/format"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
)

const swaggerSpec = `
swagger: "2.0"
info: {title: test, version: ""}
paths:
  /api/v1/test_runs:
    get:
      operationId: getTestRuns
      summary: Get list of test runs
      parameters:
        - {name: test_id, in: query, type: string, description: Only this test}
      responses:
        "200":
          description: ok
          schema:
            allOf:
              - $ref: '#/definitions/Response'
              - properties:
                  data:
                    type: array
                    items: {$ref: '#/definitions/TestRun'}
  /api/v1/test_runs/schedule:
    post:
      operationId: postTestRunsSchedule
      summary: Schedule a test run.
      parameters:
        - name: runOptions
          in: body
          required: true
          schema: {$ref: '#/definitions/ScheduleRequest'}
      responses:
        "200": {description: ok, schema: {$ref: '#/definitions/Response'}}
  /api/v1/test_run/{runId}/cancel:
    post:
      operationId: postTestRunCancel
      description: Cancels a run. It stops its tasks.
      parameters:
        - {name: runId, in: path, required: true, type: string}
      responses:
        "200": {description: ok}
  /api/v1/logs/{since}:
    get:
      summary: Get application logs
      parameters:
        - {name: since, in: path, required: true, type: integer}
      responses:
        "200": {description: ok}
  /api/v1/runs/events:
    get:
      operationId: streamRunEvents
      summary: Stream run events
      produces: [text/event-stream]
      responses:
        "200": {description: ok, schema: {type: string}}
  /api/v1/runs/{runId}/file:
    get:
      operationId: getRunFile
      summary: Download a run file
      produces: [application/octet-stream]
      parameters:
        - {name: runId, in: path, required: true, type: string}
      responses:
        "200": {description: ok, schema: {type: file}}
  /api/v1/runs/summary:
    get:
      operationId: getRunSummary
      summary: Summarise runs
      responses:
        "200":
          description: ok
          schema:
            type: object
            properties:
              tag: {type: array, items: {type: object, properties: {a: {type: string}}}}
              tag_item: {type: object, properties: {b: {type: string}}}
  /api/plugins:
    post:
      operationId: registerPlugin
      summary: Register a plugin
      consumes: [multipart/form-data]
      parameters:
        - {name: file, in: formData, type: file}
      responses:
        "200": {description: ok}
definitions:
  Response:
    type: object
    properties:
      status: {type: string}
      data: {type: object}
  TestRun:
    type: object
    required: [run_id]
    properties:
      run_id: {type: integer}
      test_id: {type: string}
      name: {type: string}
      status: {type: string}
      start_time: {type: integer}
      stop_time: {type: integer}
      tasks: {type: array, items: {type: object}}
  ScheduleRequest:
    type: object
    required: [test_id]
    properties:
      test_id: {type: string}
      allowDuplicate: {type: boolean}
      config: {type: object, additionalProperties: {}}
      queue:
        description: Where the run goes in the queue.
        allOf:
          - $ref: '#/definitions/QueueOption'
  QueueOption:
    type: object
    properties:
      mode: {type: string, enum: [append, immediate]}
`

func loadTestService(t *testing.T, cfg serviceConfig) (service, error) {
	t.Helper()

	doc, err := toOpenAPI3([]byte(swaggerSpec))
	require.NoError(t, err)

	data, err := doc.MarshalJSON()
	require.NoError(t, err)

	path := filepath.Join(t.TempDir(), "spec.json")
	require.NoError(t, os.WriteFile(path, data, 0o600))

	cfg.Name, cfg.Spec = "svc", "spec.json"

	return loadService(path, cfg)
}

func operation(t *testing.T, svc service, command string) serviceapi.Operation {
	t.Helper()

	for _, op := range svc.Operations {
		if op.Command == command {
			return op
		}
	}

	t.Fatalf("no command %s in %+v", command, svc.Operations)

	return serviceapi.Operation{}
}

func TestSwaggerOperationsBecomeCommands(t *testing.T) {
	svc, err := loadTestService(t, serviceConfig{
		Commands: map[string]string{"GET /api/v1/logs/{since}": "get-logs", "postTestRunsSchedule": "schedule-test-run"},
		Tables:   map[string]tableConfig{"getTestRuns": {Columns: []string{"run_id", "test_id", "status"}}},
	})
	require.NoError(t, err)

	commands := make([]string, 0, len(svc.Operations))
	for _, op := range svc.Operations {
		commands = append(commands, op.Command)
	}

	assert.Equal(t, []string{"get-logs", "get-run-summary", "get-test-runs", "post-test-run-cancel", "schedule-test-run"}, commands)
	assert.Len(t, svc.skipped, 3, "the event stream, the binary download and the multipart upload: %v", svc.skipped)

	schedule := operation(t, svc, "schedule-test-run")
	assert.Equal(t, "svc.schedule_test_run", schedule.ID)
	assert.Equal(t, "Schedule a test run", schedule.Summary)
	assert.True(t, schedule.BodyRequired)
	assert.Equal(t, []serviceapi.Param{
		{Name: "test_id", Wire: "test_id", In: serviceapi.InBody, Type: "string", Required: true},
		{Name: "allow_duplicate", Wire: "allowDuplicate", In: serviceapi.InBody, Type: "boolean"},
		{Name: "config", Wire: "config", In: serviceapi.InBody, Type: "object"},
		{Name: "queue", Wire: "queue", In: serviceapi.InBody, Type: "object", Description: "Where the run goes in the queue."},
	}, schedule.Params)

	runs := operation(t, svc, "get-test-runs")
	assert.Equal(t, &serviceapi.Table{Rows: []string{"data"}, Columns: []string{"run_id", "test_id", "status"}}, runs.Table)
	assert.Equal(t, []serviceapi.Param{{Name: "test_id", Wire: "test_id", In: serviceapi.InQuery, Type: "string", Description: "Only this test"}}, runs.Params)

	cancel := operation(t, svc, "post-test-run-cancel")
	assert.Equal(t, "Cancels a run", cancel.Summary, "a missing summary is the description's first sentence")
	assert.Equal(t, []serviceapi.Param{{Name: "run_id", Wire: "runId", In: serviceapi.InPath, Type: "string", Required: true}}, cancel.Params)
}

func TestDefaultColumnsPutIDsAndNamesFirst(t *testing.T) {
	svc, err := loadTestService(t, serviceConfig{Commands: map[string]string{"GET /api/v1/logs/{since}": "get-logs"}})
	require.NoError(t, err)

	assert.Equal(t, []string{"name", "status", "run_id", "start_time", "stop_time", "test_id"}, operation(t, svc, "get-test-runs").Table.Columns)
}

func TestServicesYAMLMustMatchTheSpec(t *testing.T) {
	logs := map[string]string{"GET /api/v1/logs/{since}": "get-logs"}

	for name, tc := range map[string]struct {
		cfg  serviceConfig
		want error
	}{
		"operation without an operationId": {serviceConfig{}, errUnnamed},
		"stale exclusion": {
			serviceConfig{Commands: logs, Exclude: map[string]string{"getGone": "removed upstream"}},
			errStale,
		},
		"stale command name": {
			serviceConfig{Commands: map[string]string{"GET /api/v1/logs/{since}": "get-logs", "getGone": "gone"}},
			errStale,
		},
		"column the rows lack": {
			serviceConfig{Commands: logs, Tables: map[string]tableConfig{"getTestRuns": {Columns: []string{"duration"}}}},
			errTable,
		},
		"rows the response lacks": {
			serviceConfig{Commands: logs, Tables: map[string]tableConfig{"getTestRuns": {Rows: []string{"runs"}}}},
			errTable,
		},
		"two operations with one name": {
			serviceConfig{Commands: map[string]string{"GET /api/v1/logs/{since}": "get-test-runs"}},
			errSameCommand,
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadTestService(t, tc.cfg)
			assert.ErrorIs(t, err, tc.want)
		})
	}
}

func TestTypedOperationsGetGoTypesFromTheSpecAndTheirEffectFromServicesYAML(t *testing.T) {
	svc, err := loadTestService(t, serviceConfig{
		Commands: map[string]string{"GET /api/v1/logs/{since}": "get-logs"},
		Typed:    map[string]typedConfig{"getTestRuns": {Effect: "read", Grant: "svc"}},
	})
	require.NoError(t, err)
	require.Len(t, svc.typed, 1)

	typed := svc.typed[0]
	assert.Equal(t, "svc.get_test_runs", typed.spec.ID)
	assert.Equal(t, "SvcGetTestRuns", typed.value)
	assert.Equal(t, "SvcGetTestRunsResult", typed.result)

	source, err := format.Source([]byte("package devnet\n" + typedSource(svc)))
	require.NoError(t, err, "the typed source must be valid Go:\n%s", typedSource(svc))

	for _, want := range []string{
		"type SvcGetTestRunsResult struct {\n\tData   []SvcTestRun `json:\"data,omitempty\"`\n\tStatus *string      `json:\"status,omitempty\"`\n}",
		"type SvcTestRun struct {\n\tName      *string          `json:\"name,omitempty\"`\n\tRunID     int64            `json:\"run_id\" required:\"true\"`",
		"\tTasks     []map[string]any `json:\"tasks,omitempty\"`",
		"type SvcGetTestRunsArgs struct {\n\tNetwork string  `json:\"network\" required:\"true\"",
		"\tTestID  *string `json:\"test_id,omitempty\" description:\"Only this test\"`",
		"var SvcGetTestRuns = &operations.Operation[SvcGetTestRunsArgs, SvcGetTestRunsResult]{Definition: operations.Definition{",
		"\tEffect:  operations.Read,\n\tNeeds:   operations.NeedsFeature(\"svc\"),\n\tAgent:   true,",
	} {
		assert.Contains(t, string(source), want)
	}

	renamed, err := loadTestService(t, serviceConfig{
		Commands: map[string]string{"GET /api/v1/logs/{since}": "get-logs"},
		Typed:    map[string]typedConfig{"getTestRuns": {Effect: "read", Grant: "svc", Name: "SvcListRuns"}},
	})
	require.NoError(t, err)
	assert.Equal(t, "SvcListRuns", renamed.typed[0].value)
	assert.Equal(t, "SvcListRunsResult", renamed.typed[0].result)
}

func TestATypedOperationWithoutAJSONResultReturnsMedia(t *testing.T) {
	svc, err := loadTestService(t, serviceConfig{
		Commands: map[string]string{"GET /api/v1/logs/{since}": "get-logs"},
		Typed:    map[string]typedConfig{"postTestRunCancel": {Effect: "trigger", Grant: "svc"}},
	})
	require.NoError(t, err)
	require.Len(t, svc.typed, 1)
	assert.Equal(t, "operations.Media", svc.typed[0].result)

	source, err := format.Source([]byte("package devnet\n" + typedSource(svc)))
	require.NoError(t, err)
	assert.Contains(t, string(source), "var SvcPostTestRunCancel = &operations.Operation[SvcPostTestRunCancelArgs, operations.Media]{")
}

func TestTypedOverlayMustDeclareASafeEffectAndAGrant(t *testing.T) {
	logs := map[string]string{"GET /api/v1/logs/{since}": "get-logs"}

	for name, tc := range map[string]struct {
		typed typedConfig
		key   string
		want  error
	}{
		"no effect":                      {typedConfig{Grant: "svc"}, "getTestRuns", errEffect},
		"no grant":                       {typedConfig{Effect: "read"}, "getTestRuns", errGrant},
		"another grant":                  {typedConfig{Effect: "read", Grant: "spamoor"}, "getTestRuns", errGrant},
		"a taken name":                   {typedConfig{Effect: "read", Grant: "svc", Name: "SvcTestRun"}, "getTestRuns", errGoNameTaken},
		"a write as a read":              {typedConfig{Effect: "read", Grant: "svc"}, "postTestRunCancel", errWriteAsRead},
		"two inline types with one name": {typedConfig{Effect: "read", Grant: "svc"}, "getRunSummary", errGoNameTaken},
		"not in the spec":                {typedConfig{Effect: "read", Grant: "svc"}, "getGone", errStale},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadTestService(t, serviceConfig{Commands: logs, Typed: map[string]typedConfig{tc.key: tc.typed}})
			assert.ErrorIs(t, err, tc.want)
		})
	}
}
