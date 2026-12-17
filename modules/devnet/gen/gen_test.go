package main

import (
	"go/format"
	"maps"
	"os"
	"path/filepath"
	"strings"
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

var allTyped = map[string]typedConfig{
	"getTestRuns":              {Effect: "read", Grant: "svc"},
	"postTestRunsSchedule":     {Effect: "trigger", Grant: "svc"},
	"postTestRunCancel":        {Effect: "trigger", Grant: "svc"},
	"GET /api/v1/logs/{since}": {Effect: "read", Grant: "svc"},
}

func loadTestService(t *testing.T, cfg serviceConfig) (service, error) {
	t.Helper()

	return loadTestSpec(t, swaggerSpec, cfg)
}

func loadTestSpec(t *testing.T, spec string, cfg serviceConfig) (service, error) {
	t.Helper()

	doc, err := toOpenAPI3([]byte(spec))
	require.NoError(t, err)

	data, err := doc.MarshalJSON()
	require.NoError(t, err)

	path := filepath.Join(t.TempDir(), "spec.json")
	require.NoError(t, os.WriteFile(path, data, 0o600))

	typed := maps.Clone(allTyped)
	maps.Copy(typed, cfg.Typed)
	cfg.Name, cfg.Spec, cfg.Typed = "svc", "spec.json", typed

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

	assert.Equal(t, []string{"get-logs", "get-test-runs", "post-test-run-cancel", "schedule-test-run"}, commands)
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
	})
	require.NoError(t, err)

	typed := typedByID(t, svc, "svc.get_test_runs")
	assert.Equal(t, "svc.get_test_runs", typed.spec.ID)
	assert.Equal(t, "SvcGetTestRuns", typed.value)
	assert.Equal(t, "SvcGetTestRunsResult", typed.result)

	source, err := format.Source([]byte("package devnet\n" + typedSource(svc)))
	require.NoError(t, err, "the typed source must be valid Go:\n%s", typedSource(svc))

	for _, want := range []string{
		"type SvcGetTestRunsResult struct {\n\tData   []SvcTestRun `json:\"data,omitzero\"`\n\tStatus *string      `json:\"status,omitempty\"`\n}",
		"type SvcTestRun struct {\n\tName      *string          `json:\"name,omitempty\"`\n\tRunID     int64            `json:\"run_id\" required:\"true\"`",
		"\tTasks     []map[string]any `json:\"tasks,omitzero\"`",
		"type SvcGetTestRunsArgs struct {\n\tNetwork string  `json:\"network\" required:\"true\"",
		"\tTestID  *string `json:\"test_id,omitempty\" description:\"Only this test\"`",
		"\tConfig         map[string]any `json:\"config,omitzero\"`",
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
	assert.Equal(t, "SvcListRuns", typedByID(t, renamed, "svc.get_test_runs").value)
	assert.Equal(t, "SvcListRunsResult", typedByID(t, renamed, "svc.get_test_runs").result)
}

func TestATypedOperationWithoutAJSONResultReturnsMedia(t *testing.T) {
	svc, err := loadTestService(t, serviceConfig{
		Commands: map[string]string{"GET /api/v1/logs/{since}": "get-logs"},
	})
	require.NoError(t, err)
	assert.Equal(t, "operations.Media", typedByID(t, svc, "svc.post_test_run_cancel").result)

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
		"no effect":         {typedConfig{Grant: "svc"}, "getTestRuns", errEffect},
		"no grant":          {typedConfig{Effect: "read"}, "getTestRuns", errGrant},
		"another grant":     {typedConfig{Effect: "read", Grant: "spamoor"}, "getTestRuns", errGrant},
		"a taken name":      {typedConfig{Effect: "read", Grant: "svc", Name: "SvcTestRun"}, "getTestRuns", errGoNameTaken},
		"a write as a read": {typedConfig{Effect: "read", Grant: "svc"}, "postTestRunCancel", errWriteAsRead},
		"not in the spec":   {typedConfig{Effect: "read", Grant: "svc"}, "getGone", errStale},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadTestService(t, serviceConfig{Commands: logs, Typed: map[string]typedConfig{tc.key: tc.typed}})
			assert.ErrorIs(t, err, tc.want)
		})
	}

	t.Run("two inline types with one name", func(t *testing.T) {
		_, err := loadTestSpec(t, strings.Replace(swaggerSpec, "definitions:\n", runSummaryPath+"definitions:\n", 1), serviceConfig{
			Commands: logs, Typed: map[string]typedConfig{"getRunSummary": {Effect: "read", Grant: "svc"}},
		})
		assert.ErrorIs(t, err, errGoNameTaken)
	})
}

const runSummaryPath = `  /api/v1/runs/summary:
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
`

func TestEveryOperationMustBeTyped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spec.json")

	doc, err := toOpenAPI3([]byte(swaggerSpec))
	require.NoError(t, err)

	data, err := doc.MarshalJSON()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))

	typed := maps.Clone(allTyped)
	delete(typed, "postTestRunCancel")

	_, err = loadService(path, serviceConfig{Name: "svc", Spec: "spec.json", Commands: map[string]string{"GET /api/v1/logs/{since}": "get-logs"}, Typed: typed})
	require.ErrorIs(t, err, errUntyped)
	assert.ErrorContains(t, err, "postTestRunCancel")
}

func typedByID(t *testing.T, svc service, id string) typedOperation {
	t.Helper()

	for _, op := range svc.typed {
		if op.spec.ID == id {
			return op
		}
	}

	t.Fatalf("no typed operation %s", id)

	return typedOperation{}
}

func TestAnAnswerTheSpecCannotDescribeIsPassedThrough(t *testing.T) {
	logs := map[string]string{"GET /api/v1/logs/{since}": "get-logs"}

	overridden, err := loadTestService(t, serviceConfig{Commands: logs, Typed: map[string]typedConfig{
		"getTestRuns": {Effect: "read", Grant: "svc", Media: "the service sends fields its spec lacks"},
	}})
	require.NoError(t, err)
	assert.Equal(t, "operations.Media", typedByID(t, overridden, "svc.get_test_runs").result)

	_, err = loadTestService(t, serviceConfig{Commands: logs, Typed: map[string]typedConfig{
		"postTestRunCancel": {Effect: "trigger", Grant: "svc", Media: "no reason"},
	}})
	require.ErrorIs(t, err, errStaleMedia, "an operation without a JSON result passes its answer through already")

	markdown := `  /api/v1/runs/{runId}/result:
    get:
      operationId: getRunResult
      summary: Get a run's result
      produces: [application/json, text/markdown]
      parameters:
        - {name: runId, in: path, required: true, type: string}
      responses:
        "200": {description: ok, schema: {type: string}}
`
	svc, err := loadTestSpec(t, strings.Replace(swaggerSpec, "definitions:\n", markdown+"definitions:\n", 1), serviceConfig{
		Commands: logs, Typed: map[string]typedConfig{"getRunResult": {Effect: "read", Grant: "svc"}},
	})
	require.NoError(t, err)
	assert.Equal(t, "operations.Media", typedByID(t, svc, "svc.get_run_result").result, "an answer in several content types passes through")
}
