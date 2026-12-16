package server

import (
	"encoding/json"
	"testing"

	"github.com/ethpandaops/panda/pkg/types"
)

func TestFormatClickHouseParamValueScalars(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{name: "nil is NULL", value: nil, want: `\N`},
		{name: "string", value: "network-a", want: "network-a"},
		{name: "true", value: true, want: "1"},
		{name: "false", value: false, want: "0"},
		{name: "number", value: 42, want: "42"},
		{name: "large float64 stays positional", value: float64(4595712), want: "4595712"},
		{name: "fractional float64", value: 1.5, want: "1.5"},
		{name: "json.Number", value: json.Number("4595712"), want: "4595712"},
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
		{name: "bool and nil", value: []any{true, false, nil}, want: "[true,false,NULL]"},
		{name: "nested", value: []any{[]any{"a", "b"}}, want: "[['a','b']]"},
		{name: "bools are true/false", value: []any{true, false}, want: "[true,false]"},
		{name: "large float element", value: []any{float64(4595712)}, want: "[4595712]"},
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

func TestClickHouseOutputFormatOrDefault(t *testing.T) {
	tests := []struct {
		name        string
		operationID string
		args        map[string]any
		want        string
		wantErr     bool
	}{
		{
			name:        "no format is the default",
			operationID: "clickhouse.query",
			args:        map[string]any{},
			want:        "",
		},
		{
			name:        "empty format is the default",
			operationID: "clickhouse.query",
			args:        map[string]any{"format": ""},
			want:        "",
		},
		{
			name:        "valid format passes through",
			operationID: "clickhouse.query",
			args:        map[string]any{"format": "Parquet"},
			want:        "Parquet",
		},
		{
			name:        "unsupported format is an error",
			operationID: "clickhouse.query",
			args:        map[string]any{"format": "JSON"},
			wantErr:     true,
		},
		{
			// ClickHouse format names are case-sensitive; the lookup is too.
			name:        "lowercase spelling is an error",
			operationID: "clickhouse.query",
			args:        map[string]any{"format": "parquet"},
			wantErr:     true,
		},
		{
			name:        "query_raw rejects format",
			operationID: "clickhouse.query_raw",
			args:        map[string]any{"format": "Parquet"},
			wantErr:     true,
		},
	}

	for _, format := range types.ClickHouseOutputFormats {
		t.Run("allowlisted "+format, func(t *testing.T) {
			got, err := clickHouseOutputFormatOrDefault("clickhouse.query", map[string]any{"format": format})
			if err != nil {
				t.Fatalf("clickHouseOutputFormatOrDefault(%q) returned error: %v", format, err)
			}
			if got != format {
				t.Fatalf("clickHouseOutputFormatOrDefault(%q) = %q", format, got)
			}
		})
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := clickHouseOutputFormatOrDefault(tt.operationID, tt.args)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("clickHouseOutputFormatOrDefault(%q, %v) = %q, want error", tt.operationID, tt.args, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("clickHouseOutputFormatOrDefault(%q, %v) returned error: %v", tt.operationID, tt.args, err)
			}
			if got != tt.want {
				t.Fatalf("clickHouseOutputFormatOrDefault(%q, %v) = %q, want %q", tt.operationID, tt.args, got, tt.want)
			}
		})
	}
}
