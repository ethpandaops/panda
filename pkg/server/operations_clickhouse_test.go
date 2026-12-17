package server

import (
	"encoding/json"
	"testing"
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
