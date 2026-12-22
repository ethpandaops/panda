package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClickHouseQueryPassesLargeIntegerParametersUnchanged(t *testing.T) {
	t.Parallel()

	const args = `{"datasource":"local-kurtosis","sql":"SELECT 1","parameters":{
		"slot":4595712, "max":18446744073709551615, "limit":100.0, "ratio":1.5,
		"decimal":9007199254740993.0, "slots":[4595712,9007199254740993,1e3,1.234567890123456789E+19],
		"small":-12.30e-3, "tiny":1e-1000000
	}}`

	check := func(t *testing.T, transport *recordingTransport) {
		t.Helper()
		require.NotNil(t, transport.last)
		query := transport.last.URL.Query()
		assert.Equal(t, "4595712", query.Get("param_slot"))
		assert.Equal(t, "18446744073709551615", query.Get("param_max"))
		assert.Equal(t, "100", query.Get("param_limit"))
		assert.Equal(t, "1.5", query.Get("param_ratio"))
		assert.Equal(t, "9007199254740993", query.Get("param_decimal"))
		assert.Equal(t, "[4595712,9007199254740993,1000,12345678901234567890]", query.Get("param_slots"))
		assert.Equal(t, "-0.0123", query.Get("param_small"))
		assert.Equal(t, "1e-1000000", query.Get("param_tiny"))
	}

	t.Run("operations API", func(t *testing.T) {
		transport := &recordingTransport{body: "ok\n", contentType: "text/plain"}
		svc := localAgentService(t, transport)
		body := `{"args":` + args + `}`
		rec := httptest.NewRecorder()
		localMCPHandler(svc).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/operations/clickhouse.query", strings.NewReader(body)))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		check(t, transport)
	})

	t.Run("MCP query tool", func(t *testing.T) {
		transport := &recordingTransport{body: "ok\n", contentType: "text/plain"}
		c, _ := connectMCP(t, localMCPHandler(localAgentService(t, transport)))
		text, isErr := callTool(t, c, "query", map[string]any{"operation": "clickhouse.query", "args": json.RawMessage(args)})
		require.False(t, isErr, text)
		check(t, transport)
	})
}

func TestFormatClickHouseParamValueScalars(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{name: "nil", value: nil, want: ""},
		{name: "string", value: "network-a", want: "network-a"},
		{name: "true", value: true, want: "1"},
		{name: "false", value: false, want: "0"},
		{name: "number", value: 42, want: "42"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatClickHouseParamValue(tt.value); got != tt.want {
				t.Fatalf("formatClickHouseParamValue(%v) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

func TestFormatClickHouseParamValueArrays(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{name: "strings", value: []any{"0xabc", "0xdef"}, want: "['0xabc','0xdef']"},
		{name: "numbers", value: []any{float64(1), float64(2)}, want: "[1,2]"},
		{name: "bool and nil", value: []any{true, false, nil}, want: "[1,0,NULL]"},
		{name: "nested", value: []any{[]any{"a", "b"}}, want: "[['a','b']]"},
		{name: "escaping", value: []string{"quote's", `back\slash`}, want: `['quote\'s','back\\slash']`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatClickHouseParamValue(tt.value); got != tt.want {
				t.Fatalf("formatClickHouseParamValue(%v) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}
