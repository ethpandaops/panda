package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/internal/version"
	"github.com/ethpandaops/panda/pkg/operations"
)

func runsFromRoot(cmd *cobra.Command) bool {
	if !cmd.Runnable() {
		return false
	}

	for ; cmd != nil; cmd = cmd.Parent() {
		if cmd == rootCmd {
			return true
		}
	}

	return false
}

func commandsByOperation(t *testing.T) map[string][]*cobra.Command {
	t.Helper()

	graftCatalog(rootCmd, operatorCatalog())

	byOp := map[string][]*cobra.Command{}

	for id, cmds := range grafted.byOp {
		byOp[id] = append(byOp[id], cmds...)
	}

	for id, cmds := range recipeCommands {
		byOp[id] = append(byOp[id], cmds...)
	}

	return byOp
}

func TestEveryOperationHasACommandOrASkip(t *testing.T) {
	c := operatorCatalog()
	byOp := commandsByOperation(t)
	known := map[string]bool{}

	for _, entry := range c.Operations {
		known[entry.ID] = true

		covered := slices.ContainsFunc(byOp[entry.ID], runsFromRoot)
		_, recipe := recipeCommands[entry.ID]

		switch {
		case !covered && strings.TrimSpace(entry.Skip) == "":
			t.Errorf("%s has no catalog command, recipe or Skip", entry.ID)
		case len(entry.Commands) > 0 && !slices.ContainsFunc(grafted.byOp[entry.ID], runsFromRoot):
			t.Errorf("%s has catalog commands, but the CLI built none of them", entry.ID)
		case entry.Skip != "" && recipe:
		case entry.Skip != "" && covered:
			t.Errorf("%s has a command and is skipped; remove the Skip", entry.ID)
		}
	}

	for _, entry := range c.Operations {
		if _, recipe := recipeCommands[entry.ID]; recipe && len(entry.Commands) == 0 && entry.Skip == "" {
			t.Errorf("%s runs only from a recipe, so its catalog entry needs a Skip naming it", entry.ID)
		}
	}

	for id := range recipeCommands {
		if !known[id] {
			t.Errorf("a recipe names %s, which is not an operation", id)
		}
	}
}

var coverageSamples = map[string][]string{
	"panda block-archive download": {"hoodi", "1", "0x" + strings.Repeat("ab", 32)},
	"panda clickhouse query":       {"xatu", "SELECT 1"},
	"panda clickhouse query-raw":   {"xatu", "SELECT 1"},
	"panda devnets request":        {"devnet-a", "spamoor", "GET", "/api/spammers"},
	"panda devnets services":       {},
	"panda devnets token":          {"devnet-a"},
	"panda dora validator":         {"hoodi", "1"},
	"panda evm faucet":             {"hoodi", "0x" + strings.Repeat("ab", 20)},
	"panda evm faucet-status":      {"job-1"},

	"panda prometheus label-values":      {"metrics", "job"},
	"panda prometheus labels":            {"metrics"},
	"panda prometheus query":             {"metrics", "up"},
	"panda prometheus query-range":       {"metrics", "up"},
	"panda dora epoch":                   {"hoodi", "100"},
	"panda dora link address":            {"hoodi", "0x" + strings.Repeat("ab", 20)},
	"panda dora link block":              {"hoodi", "23000000"},
	"panda dora link epoch":              {"hoodi", "100"},
	"panda dora link slot":               {"hoodi", "1000000"},
	"panda dora link validator":          {"hoodi", "1"},
	"panda dora networks":                {},
	"panda dora overview":                {"hoodi"},
	"panda dora slot":                    {"hoodi", "1000000"},
	"panda dora validators":              {"hoodi"},
	"panda forky epochs":                 {"mainnet"},
	"panda forky frame":                  {"mainnet", forkyFrameID},
	"panda forky frames":                 {"mainnet"},
	"panda forky labels":                 {"mainnet"},
	"panda forky link frame":             {"mainnet", forkyFrameID},
	"panda forky link node":              {"mainnet", "ethpandaops/mainnet/node-1"},
	"panda forky networks":               {},
	"panda forky nodes":                  {"mainnet"},
	"panda forky now":                    {"mainnet"},
	"panda forky slots":                  {"mainnet"},
	"panda forky spec":                   {"mainnet"},
	"panda tracoor bad-blobs":            {"mainnet"},
	"panda tracoor bad-blocks":           {"mainnet"},
	"panda tracoor bad-execution-blocks": {"mainnet"},
	"panda tracoor blocks":               {"mainnet"},
	"panda tracoor config":               {"mainnet"},
	"panda tracoor count":                {"mainnet", "beacon_state"},
	"panda tracoor link":                 {"mainnet", "beacon_state"},
	"panda tracoor networks":             {},
	"panda tracoor states":               {"mainnet"},
	"panda tracoor traces":               {"mainnet"},
	"panda tracoor unique":               {"mainnet", "beacon_state", "node"},
	"panda tracoor url":                  {"mainnet", "beacon_state", tracoorCaptureID},
	"panda ethnode beacon-get":           {"hoodi", "lb", "/eth/v1/node/identity"},
	"panda ethnode block":                {"hoodi", "lb"},
	"panda ethnode block-number":         {"hoodi", "lb"},
	"panda ethnode chain-id":             {"hoodi", "lb"},
	"panda ethnode config-spec":          {"hoodi", "lb"},
	"panda ethnode deposit-contract":     {"hoodi", "lb"},
	"panda ethnode exec-peers":           {"hoodi", "lb"},
	"panda ethnode exec-rpc":             {"hoodi", "lb", "eth_getBalance", `["0x00000000219ab540356cbb839cbe05303d7705fa", "latest"]`},
	"panda ethnode exec-syncing":         {"hoodi", "lb"},
	"panda ethnode finality":             {"hoodi", "lb"},
	"panda ethnode fork-schedule":        {"hoodi", "lb"},
	"panda ethnode header":               {"hoodi", "lb"},
	"panda ethnode health":               {"hoodi", "lb"},
	"panda ethnode networks":             {},
	"panda ethnode peer-list":            {"hoodi", "lb"},
	"panda ethnode peers":                {"hoodi", "lb"},
	"panda ethnode syncing":              {"hoodi", "lb"},
	"panda ethnode version":              {"hoodi", "lb"},
	"panda benchmarkoor block-logs":      {},
	"panda benchmarkoor file":            {"repricings/results/runs/r1/result.json"},
	"panda benchmarkoor index":           {},
	"panda benchmarkoor link":            {"r1", "--suite=false"},
	"panda benchmarkoor live":            {},
	"panda benchmarkoor run":             {"r1"},
	"panda benchmarkoor runs":            {},
	"panda benchmarkoor suite-stats":     {"s1"},
	"panda benchmarkoor suites":          {},
	"panda benchmarkoor tests":           {},
	"panda block-archive get":            {"hoodi", "1", "0x" + strings.Repeat("ab", 32)},
	"panda block-archive link":           {"hoodi", "1", "0x" + strings.Repeat("ab", 32)},
	"panda block-archive networks":       {},
	"panda cbt bounds":                   {"mainnet"},
	"panda cbt coverage":                 {"mainnet", "--at=-1"},
	"panda cbt external":                 {"mainnet"},
	"panda cbt intervals":                {"mainnet"},
	"panda cbt link":                     {"mainnet", "mainnet.fct_block"},
	"panda cbt models":                   {"mainnet"},
	"panda cbt networks":                 {},
	"panda cbt runs":                     {"mainnet"},
	"panda cbt transformation":           {"mainnet", "mainnet.fct_block"},
	"panda cbt transformations":          {"mainnet"},

	"panda benchmarkoor datasources":    {},
	"panda clickhouse list-datasources": {},
	"panda datasources":                 {},
	"panda devnets":                     {},
	"panda devnets clients":             {"devnet-a"},
	"panda devnets endpoints":           {"devnet-a"},
	"panda devnets forks":               {"devnet-a"},
	"panda devnets group":               {"alpha"},
	"panda devnets info":                {"devnet-a"},
	"panda devnets list":                {},
	"panda ethnode list-datasources":    {},
	"panda networks":                    {},
	"panda networks clients":            {"hoodi"},
	"panda networks endpoints":          {"hoodi"},
	"panda networks forks":              {"hoodi"},
	"panda networks info":               {"hoodi"},
	"panda networks list":               {},
	"panda prometheus list-datasources": {},
	"panda read":                        {"runbooks://finality"},
	"panda schema":                      {"xatu"},
	"panda datasets":                    {},
	"panda getting-started":             {},
	"panda resources list":              {},
	"panda resources read":              {"panda://getting-started"},
	"panda specs constant":              {"SLOTS_PER_EPOCH"},
	"panda specs constants":             {},
	"panda specs get":                   {"electra", "beacon-chain"},
	"panda upload":                      {"testdata/clickhouse_tsv.body"},
	"panda workflow list":               {},
	"panda workflow run":                {"deploy"},
	"panda workflow status":             {"deploy", "1"},
}

var operationSamples = map[string][]string{
	"benchmarkoor.link_suite": {"s1", "--suite=true"},
	"cbt.debug_coverage":      {"mainnet", "mainnet.fct_block", "--at=1749600000"},
	"cbt.get_external_model":  {"mainnet", "default.canonical_beacon_block"},
}

func sampleValue(typ string) string {
	switch typ {
	case "integer", "number":
		return "1"
	case "boolean":
		return "true"
	case "array":
		return "[]"
	case "object":
		return "{}"
	default:
		return "x"
	}
}

func sampleInvocation(cmd *cobra.Command, id string) ([]string, bool) {
	var path []string

	generated := false

	for c := cmd; c != rootCmd; c = c.Parent() {
		name := c.Name()
		if c.Annotations[annotationPlaceholder] != "" {
			name, generated = "devnet-a", true
		}

		path = append([]string{name}, path...)
	}

	if args, ok := operationSamples[id]; ok {
		return append(path, args...), true
	}

	if args, ok := coverageSamples[strings.Join(append([]string{"panda"}, path...), " ")]; ok {
		return append(path, args...), true
	}

	entry, ok := grafted.entries[id]
	if !generated || !ok || len(entry.Commands) != 1 {
		return nil, false
	}

	given := map[string]bool{"network": true}
	schema := argSchema(entry)

	for _, p := range entry.Commands[0].Positional {
		path = append(path, sampleValue(schema[p.Arg].Type))
		given[p.Arg] = true
	}

	for _, arg := range entry.Args {
		if arg.Required && !given[arg.Name] {
			for _, spec := range flagSpecs(variant{entry, entry.Commands[0]}) {
				if spec.arg == arg.Name {
					path = append(path, "--"+spec.name, sampleValue(arg.Type))
				}
			}
		}
	}

	return path, true
}

func TestEveryCommandRunsTheOperationsItCovers(t *testing.T) {
	answers := map[string]operationAnswer{
		operations.EVMFaucetStart.ID:        {contentType: "application/json", body: `{"job_id":"job-1","state":"mining","terminal":false}`},
		operations.EVMFaucetStatus.ID:       {contentType: "application/json", body: `{"job_id":"job-1","state":"confirmed","terminal":true}`},
		operations.EthNodeGetNodeVersion.ID: {contentType: "application/json", body: `{"data":{"version":"Lighthouse/v8.4.0"}}`},
	}

	for _, entry := range operatorCatalog().Operations {
		if _, ok := answers[entry.ID]; !ok {
			answers[entry.ID] = operationAnswer{contentType: "application/json", body: `{}`}
		}
	}

	calls := operationServer(t, answers)
	byOp := commandsByOperation(t)

	for _, id := range slices.Sorted(maps.Keys(byOp)) {
		for _, cmd := range byOp[id] {
			optional := !slices.Contains(strings.Split(cmd.Annotations[annotationRequires], ","), id) && !isCatalogMade(cmd)
			if !runsFromRoot(cmd) || (optional && len(grafted.byOp[id]) > 0) {
				continue
			}

			args, ok := sampleInvocation(cmd, id)
			if !ok {
				t.Errorf("%s runs %s but has no sample in coverageSamples, so nothing checks that it runs it", cmd.CommandPath(), id)

				continue
			}

			*calls = nil

			_, _ = runCommand(t, "json", args...)

			ran := make([]string, 0, len(*calls))
			for _, call := range *calls {
				ran = append(ran, call.id)
			}

			if !slices.Contains(ran, id) {
				t.Errorf("%s runs %s, but running it called %v", strings.Join(args, " "), id, ran)
			}
		}
	}
}

type operationAnswer struct {
	status      int
	contentType string
	header      http.Header
	body        string
}

func operationServer(t *testing.T, answers map[string]operationAnswer) *[]recordedOperation {
	t.Helper()

	var calls []recordedOperation

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveCatalog(w, r, operatorCatalog()) {
			return
		}

		id := strings.TrimPrefix(r.URL.Path, "/api/v2/operations/")

		var req operations.Request
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))

		calls = append(calls, recordedOperation{id: id, args: req.Args})

		answer, ok := answers[id]
		if !ok {
			http.Error(w, `{"error":"unexpected operation `+id+`"}`, http.StatusNotFound)

			return
		}

		for key, values := range answer.header {
			w.Header()[key] = values
		}

		w.Header().Set("Content-Type", answer.contentType)

		if answer.status != 0 {
			w.WriteHeader(answer.status)
		}

		_, _ = w.Write([]byte(answer.body))
	}))
	t.Cleanup(server.Close)

	setClientConfig(t, server.URL)

	return &calls
}

func runCommand(t *testing.T, format string, args ...string) (string, error) {
	t.Helper()

	outputFormat = format
	t.Cleanup(func() { outputFormat = "text" })

	if err := prepareCommands(context.Background(), args); err != nil {
		return "", err
	}

	bindPlaceholders(args)

	cmd, rest, err := rootCmd.Find(args)
	require.NoError(t, err)

	if err := cmd.ParseFlags(rest); err != nil {
		return "", err
	}

	var runErr error

	out := captureStdout(t, func() { runErr = cmd.RunE(cmd, cmd.Flags().Args()) })

	return out, runErr
}

const doraValidatorJSON = `{"validatorindex":1,"pubkey":"0x93","name":"ethpandaops","status":"active_ongoing","isonline":true,"slashed":false,` +
	`"balance":2039800834525,"effectivebalance":2039000000000,"activationeligibilityepoch":0,"activationepoch":0,` +
	`"exitepoch":18446744073709551615,"withdrawableepoch":18446744073709551615,"withdrawalcredentials":"0x02"}`

func TestRecipesRefuseAResultInAnOlderShape(t *testing.T) {
	operationServer(t, map[string]operationAnswer{
		operations.EthNodeGetNodeVersion.ID: {contentType: "application/json", body: `{"kind":"object","data":{"data":{"version":"Lighthouse/v8"}}}`},
		operations.EVMFaucetStatus.ID:       {contentType: "application/json", body: `{"kind":"object","data":{"job_id":"job-1","state":"confirmed","terminal":true}}`},
	})

	for _, tc := range []struct {
		format, id string
		command    []string
	}{
		{"text", operations.EthNodeGetNodeVersion.ID, []string{"ethnode", "version", "hoodi", "lb"}},
		{"json", operations.EthNodeGetNodeVersion.ID, []string{"ethnode", "version", "hoodi", "lb"}},
		{"text", operations.EVMFaucetStatus.ID, []string{"evm", "faucet-status", "job-1"}},
	} {
		out, err := runCommand(t, tc.format, tc.command...)

		require.Error(t, err, tc.command)
		assert.Contains(t, err.Error(), "the server answered "+tc.id+" in a shape this panda does not read", tc.command)
		assert.Empty(t, out, "%v prints nothing from an answer it cannot read", tc.command)
	}
}

func TestCommandsShowTheNoteOfATriggerWhoseAnswerDidNotFit(t *testing.T) {
	note := "workflows.dispatch ran, but its answer does not fit its result (the answer has no workflow_url); values the answer lacks are shown empty"
	operationServer(t, map[string]operationAnswer{operations.WorkflowsDispatch.ID: {
		contentType: "application/json",
		header:      http.Header{operations.NoteHeader: {note}},
		body:        `{"workflow_url":"","run_id":7}`,
	}})

	var out string

	var err error

	stderr := capture(t, &os.Stderr, func() { out, err = runCommand(t, "text", "workflow", "run", "deploy") })
	require.NoError(t, err)
	assert.Contains(t, stderr, note)
	assert.Contains(t, out, "7")
}

func TestDoraValidatorCallsDoraGetValidator(t *testing.T) {
	calls := operationServer(t, map[string]operationAnswer{
		operations.DoraGetValidator.ID: {contentType: "application/json", body: doraValidatorJSON},
	})

	out, err := runCommand(t, "text", "dora", "validator", "hoodi", "1")
	require.NoError(t, err)
	assert.Equal(t, []recordedOperation{{id: "dora.get_validator", args: map[string]any{"network": "hoodi", "index_or_pubkey": "1"}}}, *calls)

	for _, want := range []string{"Index:", "ethpandaops", "2039.800834525 ETH", "2039 ETH", "Exit epoch:                    not set"} {
		assert.Contains(t, out, want)
	}

	out, err = runCommand(t, "json", "dora", "validator", "hoodi", "1")
	require.NoError(t, err)
	assert.JSONEq(t, doraValidatorJSON, out, "--json prints the operation's result")
	assert.Contains(t, out, "18446744073709551615", "64-bit epochs survive")
}

func TestClickHouseCommandsCallClickHouseQuery(t *testing.T) {
	tsv, err := os.ReadFile("testdata/clickhouse_tsv.body")
	require.NoError(t, err)

	tabular := operationAnswer{
		contentType: "text/tab-separated-values; charset=UTF-8",
		header:      http.Header{"X-Clickhouse-Format": {"TabSeparatedWithNames"}},
		body:        string(tsv),
	}
	calls := operationServer(t, map[string]operationAnswer{operations.ClickHouseQuery.ID: tabular})

	want := []recordedOperation{{id: "clickhouse.query", args: map[string]any{"datasource": "xatu", "sql": "SELECT 1"}}}

	for _, args := range [][]string{
		{"clickhouse", "query", "xatu", "SELECT 1"},
		{"clickhouse", "xatu", "SELECT 1"},
		{"clickhouse", "query-raw", "xatu", "SELECT 1"},
	} {
		*calls = nil
		_, err := runCommand(t, "text", args...)
		require.NoError(t, err)
		assert.Equal(t, want, *calls, strings.Join(args, " "))
	}

	out, err := runCommand(t, "text", "clickhouse", "query", "xatu", "SELECT 1")
	require.NoError(t, err)
	assert.Equal(t, string(tsv), out, "query prints the rows as ClickHouse answered")

	table := `{
		"columns": ["slot", "proposer", "graffiti"],
		"rows": [["0", "0", "tab\tand\nnewline"], ["1", "3", null], ["2", "6", "tab\tand\nnewline"]]
	}`

	for _, run := range []struct{ format, command string }{
		{"text", "query-raw"},
		{"json", "query-raw"},
		{"json", "query"},
	} {
		out, err := runCommand(t, run.format, "clickhouse", run.command, "xatu", "SELECT 1")
		require.NoError(t, err, run)
		assert.JSONEq(t, table, out, "%v renders tabular Media as columns and rows, unescaping fields and reading \\N as null", run)
	}
}

func TestClickHouseOutputForOtherFormats(t *testing.T) {
	answer := func(format, contentType, body string) {
		header := http.Header{}
		if format != "" {
			header.Set("X-Clickhouse-Format", format)
		}

		operationServer(t, map[string]operationAnswer{operations.ClickHouseQuery.ID: {contentType: contentType, header: header, body: body}})
	}

	ndjson := "{\"slot\":0}\n{\"slot\":1}\n"
	answer("JSONEachRow", "application/x-ndjson; charset=UTF-8", ndjson)

	for _, run := range [][]string{{"text", "query-raw"}, {"json", "query-raw"}, {"json", "query"}, {"text", "query"}} {
		out, err := runCommand(t, run[0], "clickhouse", run[1], "xatu", "SELECT 1 FORMAT JSONEachRow")
		require.NoError(t, err, run)
		assert.Equal(t, ndjson, out, run)
	}

	answer("Parquet", "application/octet-stream", "PAR1")

	for _, run := range [][]string{{"json", "query-raw"}, {"json", "query"}} {
		_, err := runCommand(t, run[0], "clickhouse", run[1], "xatu", "SELECT 1 FORMAT Parquet")
		assert.Error(t, err, run)
	}

	out, err := runCommand(t, "text", "clickhouse", "query-raw", "xatu", "SELECT 1 FORMAT Parquet")
	require.NoError(t, err)
	assert.Equal(t, "PAR1", out)

	answer("", "text/tab-separated-values", "x\n1\n")

	for _, run := range [][]string{{"text", "query-raw"}, {"json", "query-raw"}, {"json", "query"}} {
		out, err := runCommand(t, run[0], "clickhouse", run[1], "xatu", "SELECT 1")
		assert.Error(t, err, run)
		assert.Empty(t, out, run)
	}
}

func TestSpamoorSpammerListCallsTheGeneratedOperation(t *testing.T) {
	calls := operationServer(t, map[string]operationAnswer{
		"spamoor.get_spammer_list": {contentType: "application/json", body: `[{"id":30,"name":"Fuzzing","scenario":"group","status":0}]`},
	})

	out := runDevnetCommand(t, "spamoor", "hegota-devnet-0", "get-spammer-list")
	assert.Equal(t, []recordedOperation{{id: "spamoor.get_spammer_list", args: map[string]any{"network": "hegota-devnet-0"}}}, *calls)
	assert.Contains(t, out, "Fuzzing")
}

func TestBlockArchiveDownloadWritesTheBytes(t *testing.T) {
	block := "\x64\x00\x00\x00\x80\x84\x1e\x00ssz\x00bytes"
	root := "0x" + strings.Repeat("ab", 32)
	calls := operationServer(t, map[string]operationAnswer{
		operations.BlockArchiveDownloadSSZ.ID: {contentType: "application/octet-stream", body: block},
	})

	out, err := runCommand(t, "text", "block-archive", "download", "hoodi", "2000000", root)
	require.NoError(t, err)
	assert.Equal(t, block, out)
	assert.Equal(t, []recordedOperation{{id: "block_archive.download_ssz", args: map[string]any{
		"network": "hoodi", "slot": float64(2000000), "block_root": root,
	}}}, *calls)

	_, err = runCommand(t, "text", "block-archive", "download", "hoodi", "slot-1", root)
	assert.Error(t, err)
	assert.Len(t, *calls, 1, "an invalid slot never reaches the server")
}

func TestEVMFaucetStartsAClaimAndFollowsIt(t *testing.T) {
	address := "0x2fe0a1e67f077401afe701abda74bc2df0b2cdd2"
	calls := operationServer(t, map[string]operationAnswer{
		operations.EVMFaucetStart.ID:  {contentType: "application/json", body: `{"job_id":"job-1","network":"hoodi","address":"` + address + `","state":"mining","terminal":false}`},
		operations.EVMFaucetStatus.ID: {contentType: "application/json", body: `{"job_id":"job-1","network":"hoodi","address":"` + address + `","state":"confirmed","block_number":4231936,"terminal":true}`},
	})

	out, err := runCommand(t, "json", "evm", "faucet", "hoodi", address, "--amount-wei", "1000", "--request-id", "retry-1")
	require.NoError(t, err)
	assert.Equal(t, []recordedOperation{
		{id: "evm.faucet_start", args: map[string]any{"network": "hoodi", "address": address, "amount_wei": "1000", "request_id": "retry-1"}},
		{id: "evm.faucet_status", args: map[string]any{"job_id": "job-1"}},
	}, *calls, "the recipe starts the claim, then reads its status")
	assert.JSONEq(t, `{"job_id":"job-1","network":"hoodi","address":"`+address+`","state":"confirmed","block_number":4231936,"terminal":true}`, out)

	*calls = nil
	_, err = runCommand(t, "json", "evm", "faucet-status", "job-1")
	require.NoError(t, err)
	assert.Equal(t, []recordedOperation{{id: "evm.faucet_status", args: map[string]any{"job_id": "job-1"}}}, *calls)
}

var (
	blockRoot     = "0x" + strings.Repeat("ab", 32)
	faucetAddress = "0x" + strings.Repeat("cd", 20)
)

func TestQueryAndTriggerRunOperationsByID(t *testing.T) {
	calls := operationServer(t, map[string]operationAnswer{
		operations.DoraGetValidator.ID:        {contentType: "application/json", body: doraValidatorJSON},
		operations.BlockArchiveDownloadSSZ.ID: {contentType: "application/octet-stream", body: "\x00ssz"},
		operations.EVMFaucetStart.ID:          {contentType: "application/json", body: `{"job_id":"job-2","state":"mining"}`},
	})

	out, err := runCommand(t, "text", "query", "dora.get_validator", `{"network":"hoodi","index_or_pubkey":"1"}`)
	require.NoError(t, err)
	assert.JSONEq(t, doraValidatorJSON, out)

	out, err = runCommand(t, "text", "query", "block_archive.download_ssz", `{"network":"hoodi","slot":18446744073709551615,"block_root":"`+blockRoot+`"}`)
	require.NoError(t, err)
	assert.Equal(t, "\x00ssz", out)

	_, err = runCommand(t, "text", "trigger", "evm.faucet_start", `{"network":"hoodi","address":"`+faucetAddress+`"}`)
	require.NoError(t, err)

	assert.Equal(t, []recordedOperation{
		{id: "dora.get_validator", args: map[string]any{"network": "hoodi", "index_or_pubkey": "1"}},
		{id: "block_archive.download_ssz", args: map[string]any{"network": "hoodi", "slot": 1.8446744073709552e+19, "block_root": blockRoot}},
		{id: "evm.faucet_start", args: map[string]any{"network": "hoodi", "address": faucetAddress}},
	}, *calls)

	for _, args := range [][]string{
		{"query", "evm.faucet_start"},
		{"trigger", "dora.get_validator", "{}"},
		{"query", "dora.nope"},
		{"query", "dora.get_validator", "[1]"},
	} {
		_, err := runCommand(t, "text", args...)
		assert.Error(t, err, args)
	}

	assert.Len(t, *calls, 3, "refused calls never reach the server")
}

func TestOperationsSendLargeIntegersUnchanged(t *testing.T) {
	var body []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveCatalog(w, r, operatorCatalog()) {
			return
		}

		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r.Body)
		body = buf.Bytes()

		w.Header().Set("Content-Type", "application/octet-stream")
	}))
	t.Cleanup(server.Close)
	setClientConfig(t, server.URL)

	_, err := runCommand(t, "text", "query", "block_archive.download_ssz", `{"network":"hoodi","slot":18446744073709551615,"block_root":"`+blockRoot+`"}`)
	require.NoError(t, err)
	assert.Contains(t, string(body), `"slot":18446744073709551615`)

	_, err = runCommand(t, "text", "block-archive", "download", "hoodi", "18446744073709551615", blockRoot)
	require.NoError(t, err)
	assert.Contains(t, string(body), `"slot":18446744073709551615`)
}

func TestSearchOperationsShowsTheCommandAndTheMCPCall(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveCatalog(w, r, operatorCatalog()) {
			return
		}

		require.Equal(t, "/api/v1/search/operations", r.URL.Path)
		assert.Equal(t, "validator", r.URL.Query().Get("query"))

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"query":"validator","operations":[
			{"id":"evm.faucet_status","summary":"Read a claim","tool":"query"},
			{"id":"dora.get_validator","summary":"Get one validator","tool":"query"},
			{"id":"dora.get_validators","summary":"List validators","tool":"query"},
			{"id":"network.get","summary":"Get a network","tool":"query","args":[{"name":"network","type":"string","required":true,"description":"Network name"}]},
			{"id":"example.get_thing","summary":"Get a thing","tool":"query","args":[{"name":"network","type":"string","required":true,"description":"Network name"}]},
			{"id":"example.list_things","summary":"List things","tool":"query"}
		]}`))
	}))
	t.Cleanup(server.Close)
	setClientConfig(t, server.URL)

	out, err := runCommand(t, "text", "search", "operations", "validator")
	require.NoError(t, err)

	for _, want := range []string{
		"  CLI: panda evm faucet-status <job-id>\n  MCP: query {\"operation\": \"evm.faucet_status\"",
		"  CLI: panda dora validator <network> <index-or-pubkey>\n  MCP: query {\"operation\": \"dora.get_validator\"",
		"  CLI: panda dora validators <network>\n",
		"  CLI: panda query example.list_things '<args as JSON>'\n",
		"    network (string, required): Network name\n  CLI: panda networks info <network>\n",
		"    network (string, required): Network name\n  CLI: panda query example.get_thing '{\"network\":\"<network>\"}'\n",
	} {
		assert.Contains(t, out, want)
	}
}

func TestTheCLITellsTheServerItsVersion(t *testing.T) {
	var (
		mu     sync.Mutex
		agents = map[string]string{}
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		agents[r.Method+" "+r.URL.Path] = r.UserAgent()
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"networks":[],"groups":[],"results":[]}`))
	}))
	t.Cleanup(server.Close)

	setClientConfig(t, server.URL)

	_, err := call(context.Background(), operations.NetworkList, operations.NetworkListArgs{})
	require.NoError(t, err)
	require.NoError(t, serverGetJSON(context.Background(), "/api/v1/search/examples", nil, &map[string]any{}))

	want := "panda/" + version.Version + " (" + runtime.GOOS + "/" + runtime.GOARCH + ")"

	mu.Lock()
	defer mu.Unlock()

	require.Contains(t, agents, "POST /api/v2/operations/"+operations.NetworkList.ID)
	require.Contains(t, agents, "GET /api/v1/search/examples")

	for request, agent := range agents {
		assert.Equal(t, want, agent, request)
	}
}
