package operations

import (
	"encoding/json"
	"fmt"

	"github.com/shopspring/decimal"
)

// ParseInteger returns the exact integer n holds, however it is written: 25,
// 25.0 and 2.5e1 are the same integer.
func ParseInteger(n json.Number) (int64, error) {
	if parsed, err := n.Int64(); err == nil {
		return parsed, nil
	}

	const (
		maxLength   = 64
		maxExponent = 18
	)

	if len(n) > maxLength {
		return 0, fmt.Errorf("must be an integer, got a number longer than %d characters", maxLength)
	}

	d, err := decimal.NewFromString(n.String())
	if err == nil && d.Exponent() <= maxExponent && d.Exponent() >= -maxLength && d.IsInteger() {
		if i := d.BigInt(); i.IsInt64() {
			return i.Int64(), nil
		}
	}

	return 0, fmt.Errorf("must be an integer, got %s", n)
}
