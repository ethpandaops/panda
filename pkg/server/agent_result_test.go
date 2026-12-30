package server

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

const agentResultLimit = 60_000

func resultTexts(t *testing.T, res *mcp.CallToolResult) []string {
	t.Helper()

	texts := make([]string, 0, len(res.Content))

	for _, content := range res.Content {
		text, ok := content.(mcp.TextContent)
		require.True(t, ok, "content is %T", content)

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
		res, status := agentResult("x.read", false, mediaOf(tc.contentType, tc.body), nil, agentResultLimit)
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
		res, status := agentResult("block_archive.download_ssz", false, mediaOf(tc.contentType, tc.body), nil, agentResultLimit)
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

	res, status := agentResult("x.read", false, mediaOf("application/json", "["+strings.Join(items, ",")+"]"), nil, agentResultLimit)
	require.False(t, res.IsError)
	assert.Equal(t, http.StatusOK, status)

	texts := resultTexts(t, res)
	require.Len(t, texts, 2)

	var page []json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(texts[0]), &page), "the page must be valid JSON")
	assert.Len(t, page, 59, "a 1,001-byte item and its comma fit 59 times in 60,000 bytes after the brackets")
	assert.LessOrEqual(t, len(texts[0]), agentResultLimit)

	line := strings.Repeat("x", 999) + "\n"
	res, _ = agentResult("x.read", false, mediaOf("text/tab-separated-values", "header\n"+strings.Repeat(line, 100)), nil, agentResultLimit)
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
		res, status := agentResult("x.read", false, m, nil, agentResultLimit)
		require.True(t, res.IsError, name)
		assert.Equal(t, http.StatusRequestEntityTooLarge, status, name)
	}
}

func TestAgentResultHandlesDeeplyNestedAnswersInBoundedMemory(t *testing.T) {
	const depth = 1 << 15

	for name, body := range map[string]string{
		"open":    strings.Repeat("[", 4*depth),
		"lists":   strings.Repeat("[", depth) + strings.Repeat("]", depth),
		"objects": strings.Repeat(`{"a":`, depth) + "1" + strings.Repeat("}", depth),
	} {
		var before, after runtime.MemStats

		runtime.ReadMemStats(&before)

		res, status := agentResult("x.read", false, mediaOf("application/json", body), nil, agentResultLimit)

		runtime.ReadMemStats(&after)

		assert.True(t, res.IsError, name)
		assert.Equal(t, http.StatusRequestEntityTooLarge, status, name)
		assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(20*len(body)), name)
	}
}

func TestAgentResultPagesTheLargestMemberOfAStringInAnObject(t *testing.T) {
	t.Parallel()

	content := strings.Repeat("The beacon chain spec says this line.\n", 3000)
	spec, err := json.Marshal(map[string]any{"kind": "object", "data": map[string]any{"fork": "phase0", "topic": "beacon-chain", "content": content}})
	require.NoError(t, err)

	res, _ := agentResult("specs.get_spec", false, mediaOf("application/json", string(spec)), nil, agentResultLimit)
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

	items := make([]string, 100)
	for i := range items {
		items[i] = fmt.Sprintf(`{"slot":%d,"root":"%s"}`, i, strings.Repeat("ab", 400))
	}

	growing := `{"` + strings.Repeat("<", 200) + `":1,"data":[` + strings.Join(items, ",") + `]}`

	res, _ := agentResult("x.read", false, mediaOf("application/json", growing), nil, agentResultLimit)
	require.False(t, res.IsError, "the list still has room for a page")

	for _, text := range resultTexts(t, res) {
		assert.LessOrEqual(t, len(text), agentResultLimit, "re-encoding a key must not push a page over the limit")
	}
}

func TestAgentResultTreatsAFailedStatusAsAnError(t *testing.T) {
	t.Parallel()

	for _, trigger := range []bool{false, true} {
		res, status := agentResult("x.op", trigger, operations.Media{Status: http.StatusBadGateway, ContentType: "text/plain", Body: strings.NewReader("upstream down")}, nil, agentResultLimit)
		assert.True(t, res.IsError, "trigger=%v", trigger)
		assert.Equal(t, http.StatusBadGateway, status)
	}
}

func TestAgentResultNeverEndsAPageInsideAQuotedCSVField(t *testing.T) {
	t.Parallel()

	record := `1,"` + strings.Repeat("a", 200) + "\n" + strings.Repeat("b", 790) + `"` + "\n"
	body := "id,note\n" + strings.Repeat(record, 100)

	res, _ := agentResult("x.read", false, mediaOf("text/csv; charset=UTF-8; header=present", body), nil, agentResultLimit)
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
