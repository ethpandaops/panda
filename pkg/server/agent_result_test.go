package server

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

	text := resultTexts(t, res)[0]
	assert.LessOrEqual(t, len(text), agentResultLimit+100)
	assert.True(t, strings.HasPrefix(text, "Code: 62. DB::Exception"), "the error starts with its first line, not with the JSON envelope")
	assert.Contains(t, text, fmt.Sprintf("[the error is %d bytes;", len(strings.TrimSpace(long))))

	res, status = agentResult("x.read", false, operations.Media{}, errors.New("connection refused"))
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Equal(t, []string{"connection refused"}, resultTexts(t, res))
}

func TestAgentResultPagesTheLargestMemberOfAnObject(t *testing.T) {
	t.Parallel()

	items := make([]string, 100)
	for i := range items {
		items[i] = fmt.Sprintf(`{"slot":%d,"root":"%s"}`, i, strings.Repeat("ab", 495))
	}

	envelope := `{"kind": "list", "data": [` + strings.Join(items, ", ") + `], "meta": {"total": 100}}`

	res, status := agentResult("x.read", false, mediaOf("application/json", envelope), nil)
	require.False(t, res.IsError)
	assert.Equal(t, http.StatusOK, status)

	texts := resultTexts(t, res)
	require.Len(t, texts, 2)
	assert.LessOrEqual(t, len(texts[0]), agentResultLimit)

	var paged struct {
		Kind string            `json:"kind"`
		Data []json.RawMessage `json:"data"`
		Meta map[string]int    `json:"meta"`
	}
	require.NoError(t, json.Unmarshal([]byte(texts[0]), &paged))
	assert.Equal(t, "list", paged.Kind)
	assert.Equal(t, map[string]int{"total": 100}, paged.Meta)
	require.NotEmpty(t, paged.Data)
	assert.Less(t, len(paged.Data), 100)

	for i, item := range paged.Data {
		assert.JSONEq(t, items[i], string(item))
	}

	content := strings.Repeat("The beacon chain spec says this line.\n", 3000)
	spec, err := json.Marshal(map[string]any{"kind": "object", "data": map[string]any{"fork": "phase0", "topic": "beacon-chain", "content": content}})
	require.NoError(t, err)

	res, _ = agentResult("specs.get_spec", false, mediaOf("application/json", string(spec)), nil)
	require.False(t, res.IsError)

	texts = resultTexts(t, res)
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

func TestAgentResultReportsATriggerThatRanEvenWhenItCannotShowTheResult(t *testing.T) {
	t.Parallel()

	for name, m := range map[string]operations.Media{
		"binary":       {Status: http.StatusAccepted, ContentType: "application/octet-stream", Body: strings.NewReader("\x00\x01")},
		"one big line": {ContentType: "text/plain", Body: strings.NewReader(strings.Repeat("a", agentResultLimit+1))},
		"big number":   {ContentType: "application/json", Body: strings.NewReader(strings.Repeat("1", agentResultLimit+1))},
	} {
		res, status := agentResult("x.trigger", true, m, nil)
		assert.False(t, res.IsError, name)
		assert.Less(t, status, http.StatusBadRequest, name)
		assert.Len(t, resultTexts(t, res), 1, name)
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
