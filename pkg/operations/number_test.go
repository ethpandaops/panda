package operations

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseIntegerIsExact(t *testing.T) {
	for in, want := range map[json.Number]int64{
		"25":                      25,
		"25.0":                    25,
		"5e0":                     5,
		"-2.50e1":                 -25,
		"9007199254740993.0":      9007199254740993,
		"9.223372036854775807e18": 9223372036854775807,
	} {
		got, err := ParseInteger(in)
		assert.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}

	for _, in := range []json.Number{"25.9", "9007199254740992.5", "9223372036854775808", "1e19", "1e1000000000", "1e-1000000000", json.Number("1" + strings.Repeat("0", 1000000) + "e-1000000")} {
		_, err := ParseInteger(in)
		assert.ErrorContains(t, err, "must be an integer")
	}
}
