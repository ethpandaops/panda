package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWrapClickHouseError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		// wantReplace is true when the generic hint should be swapped for the
		// table-specific clickHouseUnknownTableHint; false when the error must be
		// returned untouched so the original (richer) hint flows through.
		wantReplace bool
	}{
		{
			name:        "unknown table replaces generic hint",
			err:         &apiError{Status: 404, Message: "Code: 60. DB::Exception: Unknown table expression identifier 'otel_logs'. (UNKNOWN_TABLE)"},
			wantReplace: true,
		},
		{
			name:        "unknown database replaces generic hint",
			err:         &apiError{Status: 404, Message: "Code: 81. DB::Exception: Database bogusdb does not exist. (UNKNOWN_DATABASE)"},
			wantReplace: true,
		},
		{
			name:        "unknown datasource is returned untouched",
			err:         &apiError{Status: 404, Message: `clickhouse datasource "nonexistent" not found`},
			wantReplace: false,
		},
		{
			name:        "non-apiError is returned untouched",
			err:         errors.New("connection refused"),
			wantReplace: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := wrapClickHouseError(tt.err)

			if hasHint := strings.Contains(got.Error(), clickHouseUnknownTableHint); hasHint != tt.wantReplace {
				t.Errorf("clickHouseUnknownTableHint present = %v, want %v\nerror: %s", hasHint, tt.wantReplace, got)
			}

			if !tt.wantReplace && got != tt.err {
				t.Errorf("expected error returned untouched, got rewrapped: %s", got)
			}
		})
	}
}

func TestParseClickHouseParams(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		in      []string
		want    map[string]any
		wantErr bool
	}{
		{
			name: "empty input yields nil",
			in:   nil,
			want: nil,
		},
		{
			name: "single param",
			in:   []string{"slot=4595712"},
			want: map[string]any{"slot": "4595712"},
		},
		{
			name: "multiple params",
			in:   []string{"slot=4595712", "network=hoodi"},
			want: map[string]any{"slot": "4595712", "network": "hoodi"},
		},
		{
			name: "empty value is allowed",
			in:   []string{"q="},
			want: map[string]any{"q": ""},
		},
		{
			name: "value may contain equals",
			in:   []string{"expr=a=b"},
			want: map[string]any{"expr": "a=b"},
		},
		{
			name:    "missing equals is an error",
			in:      []string{"slot"},
			wantErr: true,
		},
		{
			name:    "empty name is an error",
			in:      []string{"=4595712"},
			wantErr: true,
		},
		{
			name:    "name with spaces is an error",
			in:      []string{"slot =5"},
			wantErr: true,
		},
		{
			name:    "duplicate name is an error",
			in:      []string{"slot=1", "slot=2"},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := parseClickHouseParams(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseClickHouseParams(%q) = %v, want error", tt.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseClickHouseParams(%q) returned error: %v", tt.in, err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("parseClickHouseParams(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

// TestRunClickHouseBareFormParsesParamFlags pins the bare
// 'panda clickhouse <datasource> <sql> --param …' form through real cobra
// argument parsing — the parent command with MaximumNArgs is the shape most
// likely to break if arg or legacy-args handling changes.
func TestRunClickHouseBareFormParsesParamFlags(t *testing.T) {
	_, requests := runClickHouseOperationTestServer(t, "col\nvalue\n")
	setOutputFormat(t, "text")

	rootCmd.SetArgs([]string{
		"clickhouse", "clickhouse-refined", "SELECT 1",
		"--param", "ids=[1,2,3]", "--param", "a=b=c",
	})
	t.Cleanup(func() { rootCmd.SetArgs([]string{}) })

	output := captureStdout(t, func() {
		require.NoError(t, rootCmd.Execute())
	})

	req := <-requests
	assert.Equal(t, map[string]any{
		"datasource": "clickhouse-refined",
		"sql":        "SELECT 1",
		"parameters": map[string]any{"ids": "[1,2,3]", "a": "b=c"},
	}, req.args)
	assert.Contains(t, output, "value")
}

func TestClickHouseCommandsRegisterParamFlag(t *testing.T) {
	// Wiring proof: init() registers --param on every clickhouse query form.
	for name, cmd := range map[string]*cobra.Command{
		"clickhouse":           clickhouseCmd,
		"clickhouse query":     clickhouseQueryCmd,
		"clickhouse query-raw": clickhouseQueryRawCmd,
	} {
		flag := cmd.Flags().Lookup("param")
		if flag == nil {
			t.Errorf("%s: --param not registered", name)
			continue
		}
		if flag.Value.Type() != "stringArray" {
			t.Errorf("%s: --param type = %s, want stringArray", name, flag.Value.Type())
		}
	}

	// --format exists on the query forms (query-raw always returns JSON).
	for name, cmd := range map[string]*cobra.Command{
		"clickhouse":       clickhouseCmd,
		"clickhouse query": clickhouseQueryCmd,
	} {
		if flag := cmd.Flags().Lookup("format"); flag == nil || flag.Value.Type() != "string" {
			t.Errorf("%s: --format not registered as a string flag", name)
		}
	}
	if clickhouseQueryRawCmd.Flags().Lookup("format") != nil {
		t.Error("clickhouse query-raw: --format must not be registered")
	}
}

type recordedRequest struct {
	path, method string
	args         map[string]any
}

// runClickHouseOperationTestServer returns a server that records the request
// and replies with a minimal body. Assertions run in the test goroutine: the
// handler only signals via a channel (t.FailNow must not run there).
func runClickHouseOperationTestServer(t *testing.T, responseBody string) (serverURL string, requests <-chan recordedRequest) {
	t.Helper()

	ch := make(chan recordedRequest, 1)
	requests = ch

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := recordedRequest{path: r.URL.Path, method: r.Method}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
			http.Error(w, "read error", http.StatusInternalServerError)
			return
		}
		var envelope struct {
			Args map[string]any `json:"args"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil {
			t.Errorf("decode request body: %v", err)
			http.Error(w, "decode error", http.StatusInternalServerError)
			return
		}
		req.args = envelope.Args
		_, _ = w.Write([]byte(responseBody))
		ch <- req
	}))
	t.Cleanup(server.Close)

	setClientConfig(t, server.URL)
	return server.URL, requests
}

func newParamCommand(t *testing.T, values ...string) *cobra.Command {
	t.Helper()

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.Flags().StringArray("param", nil, "")
	for _, value := range values {
		require.NoError(t, cmd.Flags().Set("param", value))
	}
	return cmd
}

func newFormatCommand(t *testing.T, format string) *cobra.Command {
	t.Helper()

	cmd := newParamCommand(t)
	cmd.Flags().String("format", "", "")
	if format != "" {
		require.NoError(t, cmd.Flags().Set("format", format))
	}
	return cmd
}

func TestRunClickHouseOperationSendsFormat(t *testing.T) {
	// Binary output must pass through byte-exact: the CLI is the only surface
	// allowed to carry it, and a copy or an encoding step would corrupt it.
	binary := "PAR1\x00\xff\xfe...PAR1"
	_, requests := runClickHouseOperationTestServer(t, binary)
	setOutputFormat(t, "text")

	cmd := newFormatCommand(t, "Parquet")
	output := captureStdout(t, func() {
		err := runClickHouseOperation(cmd, "clickhouse.query", "clickhouse-refined", "SELECT 1", false)
		require.NoError(t, err)
	})

	req := <-requests
	assert.Equal(t, map[string]any{
		"datasource": "clickhouse-refined",
		"sql":        "SELECT 1",
		"format":     "Parquet",
	}, req.args)
	assert.Equal(t, binary, output)
}

func TestRunClickHouseOperationFormatConflictsWithJSONOutput(t *testing.T) {
	_, requests := runClickHouseOperationTestServer(t, "col\nvalue\n")
	setOutputFormat(t, "json")

	cmd := newFormatCommand(t, "Parquet")
	err := runClickHouseOperation(cmd, "clickhouse.query", "clickhouse-refined", "SELECT 1", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "drop -o json")

	select {
	case req := <-requests:
		t.Fatalf("request sent despite --format with -o json: %+v", req)
	default:
	}
}

func TestRunClickHouseOperationRejectsUnsupportedFormat(t *testing.T) {
	_, requests := runClickHouseOperationTestServer(t, "col\nvalue\n")
	setOutputFormat(t, "text")

	cmd := newFormatCommand(t, "JSON")
	err := runClickHouseOperation(cmd, "clickhouse.query", "clickhouse-refined", "SELECT 1", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "supported:")

	select {
	case req := <-requests:
		t.Fatalf("request sent despite unsupported --format: %+v", req)
	default:
	}
}

func TestRunClickHouseOperationSendsParameters(t *testing.T) {
	_, requests := runClickHouseOperationTestServer(t, "col\nvalue\n")
	setOutputFormat(t, "text")

	// StringArray must preserve commas: a ClickHouse array literal is one value.
	cmd := newParamCommand(t, "a=1", "b=x=y", "ids=[1,2,3]")
	output := captureStdout(t, func() {
		err := runClickHouseOperation(cmd, "clickhouse.query", "clickhouse-refined", "SELECT 1", false)
		require.NoError(t, err)
	})

	req := <-requests
	assert.Equal(t, "/api/v1/operations/clickhouse.query", req.path)
	assert.Equal(t, http.MethodPost, req.method)
	assert.Equal(t, map[string]any{
		"datasource": "clickhouse-refined",
		"sql":        "SELECT 1",
		"parameters": map[string]any{"a": "1", "b": "x=y", "ids": "[1,2,3]"},
	}, req.args)
	assert.Contains(t, output, "value")
}

func TestRunClickHouseOperationOmitsParametersWithoutFlag(t *testing.T) {
	_, requests := runClickHouseOperationTestServer(t, "col\nvalue\n")
	setOutputFormat(t, "text")

	// The flag is defined (as on every clickhouse command) but unset.
	cmd := newParamCommand(t)
	output := captureStdout(t, func() {
		err := runClickHouseOperation(cmd, "clickhouse.query", "clickhouse-refined", "SELECT 1", false)
		require.NoError(t, err)
	})

	req := <-requests
	assert.Equal(t, "/api/v1/operations/clickhouse.query", req.path)
	assert.Equal(t, http.MethodPost, req.method)
	assert.Equal(t, map[string]any{
		"datasource": "clickhouse-refined",
		"sql":        "SELECT 1",
	}, req.args)
	assert.Contains(t, output, "value")
}

func TestRunClickHouseQueryRawSendsParameters(t *testing.T) {
	// query-raw parses the server's TabSeparatedWithNames body into the JSON
	// envelope client-side, so the mock must speak TSV — feeding it JSON would
	// parse as one giant header column and pass vacuously.
	_, requests := runClickHouseOperationTestServer(t, "c\n1\n")
	setOutputFormat(t, "text")

	cmd := newParamCommand(t, "a=1")
	output := captureStdout(t, func() {
		err := runClickHouseOperation(cmd, "clickhouse.query_raw", "clickhouse-refined", "SELECT 1", true)
		require.NoError(t, err)
	})

	req := <-requests
	assert.Equal(t, "/api/v1/operations/clickhouse.query_raw", req.path)
	assert.Equal(t, map[string]any{
		"datasource": "clickhouse-refined",
		"sql":        "SELECT 1",
		"parameters": map[string]any{"a": "1"},
	}, req.args)

	var envelope struct {
		Columns []string   `json:"columns"`
		Rows    [][]string `json:"rows"`
	}
	require.NoError(t, json.Unmarshal([]byte(output), &envelope))
	assert.Equal(t, []string{"c"}, envelope.Columns)
	assert.Equal(t, [][]string{{"1"}}, envelope.Rows)
}

func TestRunClickHouseOperationRejectsInvalidParamBeforeSend(t *testing.T) {
	_, requests := runClickHouseOperationTestServer(t, "col\nvalue\n")

	cmd := newParamCommand(t, "slot =5")
	err := runClickHouseOperation(cmd, "clickhouse.query", "clickhouse-refined", "SELECT 1", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name must match")

	select {
	case req := <-requests:
		t.Fatalf("request sent despite invalid --param: %+v", req)
	default:
	}
}
