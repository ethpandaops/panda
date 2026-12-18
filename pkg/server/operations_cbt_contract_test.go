package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	cbtapi "github.com/ethpandaops/cbt/pkg/api/generated"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

var cbtSpecRoutes = []struct {
	operation string
	path      string
	args      map[string]any
	params    []string
	recording string
	result    reflect.Type
}{
	{"cbt.list_models", "/models", map[string]any{"type": "external", "database": "default", "search": "block"}, []string{"type", "database", "search"},
		"cbt_mainnet_models.json", reflect.TypeFor[operations.CBTModels]()},
	{"cbt.list_external_models", "/models/external", map[string]any{"database": "default"}, []string{"database"},
		"cbt_mainnet_external_models.json", reflect.TypeFor[operations.CBTExternalModels]()},
	{"cbt.get_external_model", "/models/external/{id}", map[string]any{"id": "default.canonical_beacon_block"}, nil,
		"cbt_mainnet_external_model.json", reflect.TypeFor[operations.CBTExternalModel]()},
	{"cbt.get_external_bounds", "/models/external/bounds", map[string]any{}, nil,
		"cbt_mainnet_external_bounds.json", reflect.TypeFor[operations.CBTExternalBoundsList]()},
	{"cbt.get_external_bounds", "/models/external/{id}/bounds", map[string]any{"id": "default.canonical_beacon_block"}, nil,
		"cbt_mainnet_external_bounds_one.json", reflect.TypeFor[operations.CBTExternalBounds]()},
	{"cbt.list_transformations", "/models/transformations", map[string]any{"database": "mainnet", "type": "incremental", "status": "success"}, []string{"database", "type", "status"},
		"cbt_mainnet_transformations.json", reflect.TypeFor[operations.CBTTransformations]()},
	{"cbt.get_transformation", "/models/transformations/{id}", map[string]any{"id": "mainnet.fct_block_arrival_by_node"}, nil,
		"cbt_mainnet_transformation.json", reflect.TypeFor[operations.CBTTransformation]()},
	{"cbt.get_transformation_coverage", "/models/transformations/coverage", map[string]any{"database": "mainnet"}, []string{"database"},
		"cbt_mainnet_coverage.json", reflect.TypeFor[operations.CBTCoverageList]()},
	{"cbt.get_transformation_coverage", "/models/transformations/{id}/coverage", map[string]any{"id": "mainnet.fct_block_arrival_by_node", "database": "ignored"}, nil,
		"cbt_mainnet_coverage_one.json", reflect.TypeFor[operations.CBTCoverage]()},
	{"cbt.debug_coverage", "/models/transformations/{id}/coverage/{position}", map[string]any{"id": "mainnet.fct_attestation_vote_correctness_by_validator", "position": 1797538752}, nil,
		"cbt_mainnet_debug_coverage.json", reflect.TypeFor[operations.CBTCoverageDebug]()},
	{"cbt.get_scheduled_runs", "/models/transformations/runs", map[string]any{"database": "mainnet"}, []string{"database"},
		"cbt_mainnet_scheduled_runs.json", reflect.TypeFor[operations.CBTScheduledRuns]()},
	{"cbt.get_scheduled_runs", "/models/transformations/{id}/runs", map[string]any{"id": "mainnet.fct_data_column_availability_by_epoch"}, nil,
		"cbt_mainnet_scheduled_runs_one.json", reflect.TypeFor[operations.CBTScheduledRun]()},
	{"cbt.get_interval_types", "/interval/types", map[string]any{}, nil,
		"cbt_mainnet_interval_types.json", reflect.TypeFor[operations.CBTIntervalTypes]()},
}

func TestCBTRoutesMatchSpec(t *testing.T) {
	t.Parallel()

	spec, err := cbtapi.GetSpec()
	require.NoError(t, err)

	for _, route := range cbtSpecRoutes {
		t.Run(route.operation+" "+route.path, func(t *testing.T) {
			t.Parallel()

			transport := &recordingTransport{body: string(recorded(t, route.recording)), contentType: "application/json; charset=utf-8"}
			svc := newCBTOperationService(transport)
			args := map[string]any{"network": "testnet"}
			for key, value := range route.args {
				args[key] = value
			}
			rec := httptest.NewRecorder()
			require.True(t, serveAsOperator(svc, route.operation, rec, newCBTOpRequest(t, args)))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			renderRecorded(t, route.operation, rec)
			require.NotNil(t, transport.last)
			assert.Equal(t, http.MethodGet, transport.last.Method)
			assert.Equal(t, "/api/v1"+strings.NewReplacer("{id}", stringArgOf(args, "id"), "{position}", stringArgOf(args, "position")).Replace(route.path), transport.last.URL.Path)
			assert.Len(t, transport.last.URL.Query(), len(route.params))

			item := spec.Paths.Find(route.path)
			require.NotNil(t, item, "path %s missing from the CBT OpenAPI spec", route.path)

			operation := item.GetOperation(http.MethodGet)
			require.NotNil(t, operation, "path %s has no GET operation in the CBT OpenAPI spec", route.path)

			declared := make(map[string]bool, len(operation.Parameters))
			for _, ref := range operation.Parameters {
				if ref.Value != nil && ref.Value.In == "query" {
					declared[ref.Value.Name] = true
				}
			}

			for _, param := range route.params {
				assert.Equal(t, args[param], transport.last.URL.Query().Get(param))
				assert.True(t, declared[param],
					"query param %q is not declared on GET %s in the CBT OpenAPI spec", param, route.path)
			}

			response := operation.Responses.Value("200")
			require.NotNil(t, response, "GET %s has no 200 answer in the CBT OpenAPI spec", route.path)

			for _, mismatch := range schemaMismatches(response.Value.Content.Get("application/json").Schema, route.result, "", true, reflect.TypeFor[operations.CBTDependency]()) {
				t.Errorf("GET %s: %s", route.path, mismatch)
			}

			requireRecordedFieldsKnown(t, recorded(t, route.recording), route.result)
		})
	}
}

func stringArgOf(args map[string]any, key string) string {
	if value, ok := args[key]; ok {
		data, _ := json.Marshal(value)

		return strings.Trim(string(data), `"`)
	}

	return ""
}

func TestCBTSpecServesAPIV1(t *testing.T) {
	t.Parallel()

	spec, err := cbtapi.GetSpec()
	require.NoError(t, err)

	require.NotEmpty(t, spec.Servers)

	for _, server := range spec.Servers {
		assert.True(t, strings.HasSuffix(server.URL, "/api/v1"),
			"CBT spec server %q is not rooted at /api/v1", server.URL)
	}
}

func TestCBTOperationsDecodeTheRecordedMainnetAnswers(t *testing.T) {
	t.Parallel()

	execute := func(t *testing.T, id, recording string, args map[string]any) []byte {
		t.Helper()

		transport := &recordingTransport{body: string(recorded(t, recording)), contentType: "application/json; charset=utf-8"}
		args["network"] = "testnet"

		media, data, err := executeAsOperator(t, newCBTOperationService(transport), id, args)
		require.NoError(t, err)
		assert.Equal(t, "application/json", media.ContentType)

		return data
	}

	var transformation operations.CBTTransformation
	require.NoError(t, json.Unmarshal(execute(t, operations.CBTGetTransformation.ID, "cbt_mainnet_transformation.json", map[string]any{"id": "mainnet.fct_block_arrival_by_node"}), &transformation))
	assert.Equal(t, "incremental", transformation.Type)
	assert.Equal(t, "sql", transformation.ContentType)
	assert.Contains(t, transformation.Content, "-- Keep validated competing roots")

	var transformations operations.CBTTransformations
	require.NoError(t, json.Unmarshal(execute(t, operations.CBTListTransformations.ID, "cbt_mainnet_transformations.json", map[string]any{}), &transformations))
	require.Len(t, transformations.Models, 2)
	assert.Equal(t, []operations.CBTDependency{
		{Model: "mainnet.int_attestation_attested_canonical"},
		{AnyOf: []string{"mainnet.int_attestation_attested_canonical", "mainnet.int_attestation_attested_head"}},
		{Model: "mainnet.fct_block_proposer"},
		{Model: "default.canonical_beacon_committee"},
		{Model: "default.canonical_beacon_block"},
	}, transformations.Models[0].DependsOn, "an OR group stays a group")
	assert.Equal(t, "@every 24h", *transformations.Models[1].Schedule)

	var whole map[string]any
	require.NoError(t, json.Unmarshal(execute(t, operations.CBTListTransformations.ID, "cbt_mainnet_transformations.json", map[string]any{}), &whole))
	assert.Equal(t, []any{"mainnet.int_attestation_attested_canonical", "mainnet.int_attestation_attested_head"},
		whole["models"].([]any)[0].(map[string]any)["depends_on"].([]any)[1], "an OR group is a list again in the result")

	debugged := execute(t, operations.CBTDebugCoverage.ID, "cbt_mainnet_debug_coverage.json", map[string]any{"id": "x.y", "position": 1})

	var validation struct {
		Validation map[string]json.RawMessage `json:"validation"`
	}
	require.NoError(t, json.Unmarshal(debugged, &validation))
	assert.JSONEq(t, `[]`, string(validation.Validation["blocking_gaps"]), "no blocking gaps stays an empty list")

	var debug operations.CBTCoverageDebug
	require.NoError(t, json.Unmarshal(debugged, &debug))
	assert.Equal(t, "mainnet.fct_attestation_vote_correctness_by_validator", debug.ModelID)
	assert.NotEmpty(t, debug.Dependencies)
	assert.True(t, slices.ContainsFunc(debug.Dependencies, func(d operations.CBTDependencyDebug) bool { return len(d.ChildDependencies) > 0 }), "child dependencies survive")

	var bounds operations.CBTExternalBoundsList
	require.NoError(t, json.Unmarshal(execute(t, operations.CBTGetExternalBounds.ID, "cbt_mainnet_external_bounds_one.json", map[string]any{"id": "default.canonical_beacon_block"}), &bounds))
	require.Len(t, bounds.Bounds, 1, "one model's bounds come back as a list of one")
	assert.Equal(t, int64(1), bounds.Total)
	assert.Equal(t, "default.canonical_beacon_block", bounds.Bounds[0].ID)
	assert.Equal(t, "2026-05-29T02:31:36.443858582Z", bounds.Bounds[0].InitialScanStarted.Format("2006-01-02T15:04:05.999999999Z07:00"), "nanosecond scan times survive")

	var coverage operations.CBTCoverageList
	require.NoError(t, json.Unmarshal(execute(t, operations.CBTGetTransformationCoverage.ID, "cbt_mainnet_coverage_one.json", map[string]any{"id": "mainnet.fct_block_arrival_by_node"}), &coverage))
	require.Len(t, coverage.Coverage, 1)
	assert.Len(t, coverage.Coverage[0].Ranges, 3)

	var runs operations.CBTScheduledRuns
	require.NoError(t, json.Unmarshal(execute(t, operations.CBTGetScheduledRuns.ID, "cbt_mainnet_scheduled_runs_one.json", map[string]any{"id": "mainnet.fct_data_column_availability_by_epoch"}), &runs))
	require.Len(t, runs.Runs, 1)
	assert.Equal(t, int64(1), runs.Total)
}

func TestCBTAnswersThatAreNotTheResultAreRefused(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		id     string
		args   map[string]any
		status int
		body   string
		want   int
	}{
		"missing required field":   {operations.CBTGetExternalModel.ID, map[string]any{"id": "a.b"}, http.StatusOK, `{"id":"a.b","database":"a"}`, http.StatusBadGateway},
		"another shape":            {operations.CBTListModels.ID, map[string]any{}, http.StatusOK, `{"items":[]}`, http.StatusBadGateway},
		"null":                     {operations.CBTGetIntervalTypes.ID, map[string]any{}, http.StatusOK, `null`, http.StatusBadGateway},
		"wrong type of dependency": {operations.CBTGetTransformation.ID, map[string]any{"id": "a.b"}, http.StatusOK, `{"id":"a.b","database":"a","table":"b","type":"scheduled","content_type":"sql","content":"x","depends_on":[1]}`, http.StatusBadGateway},
		"CBT not found":            {operations.CBTGetTransformation.ID, map[string]any{"id": "nope.nope"}, http.StatusNotFound, string(recorded(t, "cbt_mainnet_not_found.json")), http.StatusNotFound},
	} {
		transport := &recordingTransport{status: tc.status, body: tc.body, contentType: "application/json"}
		tc.args["network"] = "testnet"

		_, _, err := executeAsOperator(t, newCBTOperationService(transport), tc.id, tc.args)
		require.Error(t, err, name)
		assert.Equal(t, tc.want, resultStatus(operations.Media{}, err), name)

		if tc.status == http.StatusNotFound {
			assert.Equal(t, "CBT: model not found", err.Error(), name)
		}
	}
}
