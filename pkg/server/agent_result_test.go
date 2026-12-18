package server

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/cartographoor/pkg/discovery"

	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/operations"
)

func resultTexts(t *testing.T, res *mcp.CallToolResult) []string {
	t.Helper()

	texts := make([]string, 0, len(res.Content))

	for _, content := range res.Content {
		text, ok := content.(mcp.TextContent)
		require.True(t, ok, "content %T is not text", content)

		texts = append(texts, text.Text)
	}

	return texts
}

func mediaOf(contentType, body string) operations.Media {
	return operations.Media{ContentType: contentType, Body: strings.NewReader(body)}
}

func TestAgentResultReturnsTextWholeAndRefusesBinary(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ contentType, body string }{
		{"application/json", `{"validatorindex":1}`},
		{"text/tab-separated-values; charset=UTF-8", "slot\troot\n1\t0xab\n"},
		{"application/x-ndjson; charset=UTF-8", "{\"a\":1}\n"},
		{"text/csv; charset=UTF-8; header=present", "a,b\n1,2\n"},
		{"application/x-yaml", "spammers:\n- id: 100\n"},
	} {
		res, status := agentResult("x.read", false, mediaOf(tc.contentType, tc.body), nil)
		assert.False(t, res.IsError, tc.contentType)
		assert.Equal(t, []string{tc.body}, resultTexts(t, res), tc.contentType)
		assert.Equal(t, http.StatusOK, status)
	}

	for _, tc := range []struct{ contentType, body string }{
		{"application/octet-stream", "\x64\x00\x00\x00ssz"},
		{"application/octet-stream", "PAR1"},
		{"text/plain", "\xff\xfe not utf-8"},
		{"", "\x00\x01\x02"},
	} {
		res, status := agentResult("block_archive.download_ssz", false, mediaOf(tc.contentType, tc.body), nil)
		require.True(t, res.IsError, "%q", tc.body)
		assert.Equal(t, http.StatusNotAcceptable, status)
		assert.Len(t, resultTexts(t, res), 1)
	}
}

func TestAgentResultPagesWholeValuesOverTheLimit(t *testing.T) {
	t.Parallel()

	item := `{"slot":` + strings.Repeat("1", 991) + `}`
	items := make([]string, 100)

	for i := range items {
		items[i] = item
	}

	res, status := agentResult("x.read", false, mediaOf("application/json", "["+strings.Join(items, ",")+"]"), nil)
	require.False(t, res.IsError)
	assert.Equal(t, http.StatusOK, status)

	texts := resultTexts(t, res)
	require.Len(t, texts, 2)

	var page []json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(texts[0]), &page), "the page must be valid JSON")
	assert.Len(t, page, 59, "a 1,001-byte item and its comma fit 59 times in 60,000 bytes after the brackets")
	assert.LessOrEqual(t, len(texts[0]), agentResultLimit)

	line := strings.Repeat("x", 999) + "\n"
	res, _ = agentResult("x.read", false, mediaOf("text/tab-separated-values", "header\n"+strings.Repeat(line, 100)), nil)
	texts = resultTexts(t, res)
	require.Len(t, texts, 2)
	assert.Equal(t, "header\n"+strings.Repeat(line, 59), texts[0], "pages end on a whole line")
}

func TestAgentResultRefusesOneValueOverTheLimit(t *testing.T) {
	t.Parallel()

	for name, m := range map[string]operations.Media{
		"object":      mediaOf("application/json", `{"data":"`+strings.Repeat("a", agentResultLimit)+`"}`),
		"giant item":  mediaOf("application/json", `["`+strings.Repeat("a", agentResultLimit)+`"]`),
		"giant line":  mediaOf("text/plain", strings.Repeat("a", agentResultLimit+1)),
		"broken JSON": mediaOf("application/json", `[`+strings.Repeat(`1,`, agentResultLimit)),
	} {
		res, status := agentResult("x.read", false, m, nil)
		require.True(t, res.IsError, name)
		assert.Equal(t, http.StatusRequestEntityTooLarge, status, name)
	}
}

func TestAgentResultKeepsTheWholeError(t *testing.T) {
	t.Parallel()

	res, status := agentResult("x.read", false, operations.Media{}, operations.NewError(http.StatusNotFound, "Dora has no validator 9 on hoodi"))
	require.True(t, res.IsError)
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, []string{"Dora has no validator 9 on hoodi"}, resultTexts(t, res))

	long := strings.Repeat("Code: 62. DB::Exception: Syntax error at position 1 ...\n", 2000)
	res, status = agentResult("clickhouse.query", false, operations.Media{}, operations.NewError(http.StatusBadRequest, long))
	assert.Equal(t, http.StatusBadRequest, status)

	shown, _, found := strings.Cut(resultTexts(t, res)[0], "\n\n[")
	require.True(t, found)
	assert.LessOrEqual(t, len(shown), agentResultLimit)
	assert.True(t, strings.HasPrefix(long, shown), "the error is its own first lines, not the JSON envelope")
	assert.True(t, strings.HasSuffix(shown, "\n"), "the error is cut after a whole line")

	res, status = agentResult("x.read", false, operations.Media{}, errors.New("connection refused"))
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Equal(t, []string{"connection refused"}, resultTexts(t, res))
}

func TestAgentResultPagesTheLargestMemberOfAStringInAnObject(t *testing.T) {
	t.Parallel()

	content := strings.Repeat("The beacon chain spec says this line.\n", 3000)
	spec, err := json.Marshal(map[string]any{"kind": "object", "data": map[string]any{"fork": "phase0", "topic": "beacon-chain", "content": content}})
	require.NoError(t, err)

	res, _ := agentResult("specs.get_spec", false, mediaOf("application/json", string(spec)), nil)
	require.False(t, res.IsError)

	texts := resultTexts(t, res)
	require.Len(t, texts, 2)
	assert.LessOrEqual(t, len(texts[0]), agentResultLimit)

	var doc struct {
		Data struct {
			Fork    string `json:"fork"`
			Content string `json:"content"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(texts[0]), &doc))
	assert.Equal(t, "phase0", doc.Data.Fork)
	assert.NotEmpty(t, doc.Data.Content)
	assert.True(t, strings.HasPrefix(content, doc.Data.Content))
	assert.True(t, strings.HasSuffix(doc.Data.Content, "\n"), "the content ends on a whole line")

	for _, text := range []string{content, strings.TrimSuffix(content, "\n")} {
		encoded, err := json.Marshal(text)
		require.NoError(t, err)

		p, ok := firstPage("application/json", encoded, agentResultLimit)
		require.True(t, ok)
		assert.Equal(t, 3000, p.total, "a trailing line break ends the last line; it does not start another")
	}
}

func TestAgentResultNeverReturnsAPageOverTheLimit(t *testing.T) {
	t.Parallel()

	items := make([]string, 50)
	for i := range items {
		items[i] = fmt.Sprintf(`{"slot":%d,"root":"%s"}`, i, strings.Repeat("ab", 400))
	}

	growing := `{"` + strings.Repeat("<", 20_000) + `":1,"data":[` + strings.Join(items, ",") + `]}`

	res, _ := agentResult("x.read", false, mediaOf("application/json", growing), nil)
	for _, text := range resultTexts(t, res) {
		assert.LessOrEqual(t, len(text), agentResultLimit, "re-encoding a key must not push a page over the limit")
	}
}

func TestAgentResultTreatsAFailedStatusAsAnError(t *testing.T) {
	t.Parallel()

	for _, trigger := range []bool{false, true} {
		res, status := agentResult("x.op", trigger, operations.Media{Status: http.StatusBadGateway, ContentType: "text/plain", Body: strings.NewReader("upstream down")}, nil)
		assert.True(t, res.IsError, "trigger=%v", trigger)
		assert.Equal(t, http.StatusBadGateway, status)
	}
}

func allocatedBy(run func()) uint64 {
	var before, after runtime.MemStats

	runtime.GC()
	runtime.ReadMemStats(&before)
	run()
	runtime.ReadMemStats(&after)

	return after.TotalAlloc - before.TotalAlloc
}

func TestAgentResultPagingCostGrowsLinearlyWithTheResult(t *testing.T) {
	quoted := "id,note\n1,\"" + strings.Repeat("abcdefghi\n", 10_000) + "\"\n"
	nested := strings.Repeat(`{"a":`, 400) + `[` + strings.Repeat(`"abcdefghi",`, 10_000) + `1]` + strings.Repeat(`}`, 400)

	for name, m := range map[string]struct{ contentType, body string }{
		"one quoted CSV field over many lines":  {"text/csv; charset=UTF-8; header=present", quoted},
		"an array inside deeply nested objects": {"application/json", nested},
	} {
		allocated := allocatedBy(func() { agentResult("x.read", false, mediaOf(m.contentType, m.body), nil) })
		assert.Less(t, allocated, uint64(64*len(m.body)), "%s: paging %d bytes allocated %d", name, len(m.body), allocated)
	}
}

func TestAgentResultNeverEndsAPageInsideAQuotedCSVField(t *testing.T) {
	t.Parallel()

	record := `1,"` + strings.Repeat("a", 200) + "\n" + strings.Repeat("b", 790) + `"` + "\n"
	body := "id,note\n" + strings.Repeat(record, 100)

	res, _ := agentResult("x.read", false, mediaOf("text/csv; charset=UTF-8; header=present", body), nil)
	require.False(t, res.IsError)

	texts := resultTexts(t, res)
	require.Len(t, texts, 2)

	rows, err := csv.NewReader(strings.NewReader(texts[0])).ReadAll()
	require.NoError(t, err)
	require.Greater(t, len(rows), 1)

	for _, row := range rows[1:] {
		assert.Equal(t, []string{"1", strings.Repeat("a", 200) + "\n" + strings.Repeat("b", 790)}, row)
	}
}

func TestAgentResultCutsALongOneLineErrorOnACharacter(t *testing.T) {
	t.Parallel()

	message := "x" + strings.Repeat("é", agentResultLimit)

	res, status := agentResult("x.read", false, operations.Media{}, operations.NewError(http.StatusBadGateway, message))
	require.True(t, res.IsError)
	assert.Equal(t, http.StatusBadGateway, status)

	text := resultTexts(t, res)[0]
	shown, _, found := strings.Cut(text, "\n\n[")
	require.True(t, found)
	assert.True(t, utf8.ValidString(text))
	assert.NotEmpty(t, shown)
	assert.LessOrEqual(t, len(shown), agentResultLimit)
	assert.True(t, strings.HasPrefix(message, shown))
}

func hostedToolCall(t *testing.T, transport *recordingTransport, perms hosted.Permissions, tool, id string, args map[string]any) (*mcp.CallToolResult, []string) {
	t.Helper()

	usage := &usageCapture{}
	svc := hostedTestService(t, transport, parityRoutes)
	svc.cartographoorClient = tracoorOperationCartographoor{networks: map[string]discovery.Network{
		"devnet-a": {Status: "active", ServiceURLs: &discovery.ServiceURLs{
			Spamoor:   "https://spamoor.devnet-a.ethpandaops.io",
			Upgradoor: "https://upgradoor.devnet-a.ethpandaops.io",
		}},
	}}
	c, _ := connectMCP(t, publicTestHandler(svc, asTestConnection(testConnection(svc, perms, usage.record))))

	res, err := c.CallTool(context.Background(), mcp.CallToolRequest{Params: mcp.CallToolParams{Name: tool, Arguments: map[string]any{"operation": id, "args": args}}})
	require.NoError(t, err)

	return res, usage.take()
}

func TestTheQueryToolPagesTheLargestMemberOfAnObject(t *testing.T) {
	t.Parallel()

	rows := make([]string, 100)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"slot":%d,"root":"%s"}`, i, strings.Repeat("ab", 495))
	}

	answer := `{"meta": [{"name": "slot"}, {"name": "root"}], "data": [` + strings.Join(rows, ", ") + `], "rows": 100}`
	transport := &recordingTransport{body: answer, contentType: "application/json; charset=UTF-8"}

	res, usage := hostedToolCall(t, transport, hosted.Permissions{Datasources: []string{"clickhouse/xatu"}},
		"query", operations.ClickHouseQuery.ID, map[string]any{"datasource": "xatu", "sql": "SELECT slot, root FROM blocks FORMAT JSON"})
	require.False(t, res.IsError)
	assert.Equal(t, []string{operations.ClickHouseQuery.ID + " failed=false denied=false"}, usage)

	texts := resultTexts(t, res)
	require.Len(t, texts, 2)
	assert.LessOrEqual(t, len(texts[0]), agentResultLimit)

	var paged struct {
		Meta []map[string]string `json:"meta"`
		Data []json.RawMessage   `json:"data"`
		Rows int                 `json:"rows"`
	}
	require.NoError(t, json.Unmarshal([]byte(texts[0]), &paged))
	assert.Equal(t, []map[string]string{{"name": "slot"}, {"name": "root"}}, paged.Meta)
	assert.Equal(t, 100, paged.Rows)
	require.NotEmpty(t, paged.Data)
	assert.Less(t, len(paged.Data), 100)

	for i, row := range paged.Data {
		assert.JSONEq(t, rows[i], string(row))
	}
}

func TestTheTriggerToolReportsAnActionThatRanAsASuccess(t *testing.T) {
	t.Parallel()

	for name, transport := range map[string]*recordingTransport{
		"one big line": {body: strings.Repeat("a", agentResultLimit+1), contentType: "text/plain"},
		"binary":       {status: http.StatusAccepted, body: "\x00\x01\x02", contentType: "application/octet-stream"},
	} {
		res, usage := hostedToolCall(t, transport, hosted.Permissions{Workflows: []string{"deploy"}, Features: []string{"spamoor"}},
			"trigger", "spamoor.start_spammer", map[string]any{"network": "devnet-a", "id": 1})
		assert.False(t, res.IsError, name)
		assert.Len(t, resultTexts(t, res), 1, name)
		assert.Equal(t, 1, transport.calls, name)
		assert.Equal(t, []string{"spamoor.start_spammer failed=false denied=false"}, usage, name)
	}
}

func TestATriggerThatRanReturnsAnAnswerThatDoesNotFitWithANote(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		id, answer, shown string
		perms             hosted.Permissions
		args              map[string]any
	}{
		{
			operations.WorkflowsDispatch.ID, `{"run_id":7,"run_url":"https://github.com/example/app/actions/runs/7"}`,
			`{"workflow_url":"","run_id":7,"run_url":"https://github.com/example/app/actions/runs/7"}`,
			hosted.Permissions{Workflows: []string{"deploy"}}, map[string]any{"workflow": "deploy"},
		},
		{
			"upgradoor.abort", `{"hosts":["host-1"]}`, `{"hosts":["host-1"],"message":""}`,
			hosted.Permissions{Features: []string{"upgradoor"}, Workflows: []string{"deploy"}}, map[string]any{"network": "devnet-a", "rollout": "r-1"},
		},
	} {
		transport := &recordingTransport{body: tc.answer, contentType: "application/json"}
		res, usage := hostedToolCall(t, transport, tc.perms, "trigger", tc.id, tc.args)
		require.False(t, res.IsError, tc.id)
		assert.Equal(t, 1, transport.calls, tc.id)
		assert.Equal(t, []string{tc.id + " failed=false denied=false"}, usage, tc.id)

		texts := resultTexts(t, res)
		require.Len(t, texts, 2, tc.id)
		assert.JSONEq(t, tc.shown, texts[0], tc.id)
		assert.Contains(t, texts[1], tc.id+" ran", tc.id)

		args, err := json.Marshal(tc.args)
		require.NoError(t, err)

		transport = &recordingTransport{body: tc.answer, contentType: "application/json"}
		svc := hostedTestService(t, transport, parityRoutes)
		svc.cartographoorClient = tracoorOperationCartographoor{networks: map[string]discovery.Network{
			"devnet-a": {Status: "active", ServiceURLs: &discovery.ServiceURLs{Upgradoor: "https://upgradoor.devnet-a.ethpandaops.io"}},
		}}
		rec := hostedOperation(t, svc, tc.perms, tc.id, string(args))
		assert.Equal(t, http.StatusOK, rec.Code, tc.id)
		assert.JSONEq(t, tc.shown, rec.Body.String(), tc.id)
		assert.Contains(t, rec.Header().Get(operations.NoteHeader), tc.id+" ran", tc.id)
	}

	transport := &recordingTransport{body: `{"unexpected":true}`, contentType: "application/json"}
	res, usage := hostedToolCall(t, transport, hosted.Permissions{Features: []string{"spamoor"}, Workflows: []string{"deploy"}},
		"trigger", "spamoor.create_spammer", map[string]any{"network": "devnet-a", "name": "x", "scenario": "eoatx"})
	assert.True(t, res.IsError, "an answer that is not even the result's kind is still a failure")
	assert.Equal(t, []string{"spamoor.create_spammer failed=true denied=false"}, usage)
}
