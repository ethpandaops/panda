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

func TestRunClickHouseOperationSendsParameters(t *testing.T) {
	var gotArgs map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/operations/clickhouse.query" {
			http.NotFound(w, r)
			return
		}

		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var envelope struct {
			Args map[string]any `json:"args"`
		}
		require.NoError(t, json.Unmarshal(body, &envelope))
		gotArgs = envelope.Args

		_, err = w.Write([]byte("col\nvalue\n"))
		require.NoError(t, err)
	}))
	defer server.Close()

	setClientConfig(t, server.URL)
	setOutputFormat(t, "text")

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.Flags().StringArray("param", nil, "")
	require.NoError(t, cmd.Flags().Set("param", "a=1"))
	require.NoError(t, cmd.Flags().Set("param", "b=x=y"))

	output := captureStdout(t, func() {
		err := runClickHouseOperation(cmd, "clickhouse.query", "clickhouse-refined", "SELECT 1", false)
		require.NoError(t, err)
	})

	assert.Equal(t, map[string]any{
		"datasource": "clickhouse-refined",
		"sql":        "SELECT 1",
		"parameters": map[string]any{"a": "1", "b": "x=y"},
	}, gotArgs)
	assert.Contains(t, output, "value")
}

func TestRunClickHouseOperationOmitsParametersWithoutFlag(t *testing.T) {
	var gotArgs map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var envelope struct {
			Args map[string]any `json:"args"`
		}
		require.NoError(t, json.Unmarshal(body, &envelope))
		gotArgs = envelope.Args

		_, err = w.Write([]byte("col\nvalue\n"))
		require.NoError(t, err)
	}))
	defer server.Close()

	setClientConfig(t, server.URL)
	setOutputFormat(t, "text")

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	// The flag is defined on every clickhouse command; leaving it unset is the
	// case under test.
	cmd.Flags().StringArray("param", nil, "")
	output := captureStdout(t, func() {
		err := runClickHouseOperation(cmd, "clickhouse.query", "clickhouse-refined", "SELECT 1", false)
		require.NoError(t, err)
	})

	assert.NotContains(t, gotArgs, "parameters")
	assert.Contains(t, output, "value")
}
