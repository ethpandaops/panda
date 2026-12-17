package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const clickHouseLargeIntegerParameters = `{"slot": 4595712, "max": 18446744073709551615, "slots": [4595712, 9007199254740993, 1e3], "limit": 100.0, "ratio": 1.5}`

var clickHouseLargeIntegerParams = map[string]string{
	"param_slot":  "4595712",
	"param_max":   "18446744073709551615",
	"param_slots": "[4595712,9007199254740993,1000]",
	"param_limit": "100",
	"param_ratio": "1.5",
}

func TestClickHouseQueryPassesLargeIntegerParametersUnchanged(t *testing.T) {
	t.Parallel()

	t.Run("operations API", func(t *testing.T) {
		t.Parallel()

		transport := &recordingTransport{body: "ok\n", contentType: "text/plain"}
		svc := localAgentService(t, transport)

		body := `{"args": {"datasource": "local-kurtosis", "sql": "SELECT 1", "parameters": ` + clickHouseLargeIntegerParameters + `}}`
		rec := httptest.NewRecorder()
		localMCPHandler(svc).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/operations/clickhouse.query", strings.NewReader(body)))

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %q, want 200", rec.Code, rec.Body.String())
		}

		assertClickHouseParams(t, transport)
	})

	t.Run("MCP query tool", func(t *testing.T) {
		t.Parallel()

		transport := &recordingTransport{body: "ok\n", contentType: "text/plain"}
		c, _ := connectMCP(t, localMCPHandler(localAgentService(t, transport)))

		var parameters map[string]any
		decoder := json.NewDecoder(strings.NewReader(clickHouseLargeIntegerParameters))
		decoder.UseNumber()
		if err := decoder.Decode(&parameters); err != nil {
			t.Fatalf("decoding parameters: %v", err)
		}

		text, isErr := callTool(t, c, "query", map[string]any{
			"operation": "clickhouse.query",
			"args":      map[string]any{"datasource": "local-kurtosis", "sql": "SELECT 1", "parameters": parameters},
		})
		if isErr {
			t.Fatalf("query failed: %s", text)
		}

		assertClickHouseParams(t, transport)
	})
}

func assertClickHouseParams(t *testing.T, transport *recordingTransport) {
	t.Helper()

	if transport.last == nil {
		t.Fatal("no request reached ClickHouse")
	}

	query := transport.last.URL.Query()
	for name, want := range clickHouseLargeIntegerParams {
		if got := query.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}
