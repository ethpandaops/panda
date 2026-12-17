package server

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
)

func decodeJSONNumbers(r io.Reader, dst any) error {
	decoder := json.NewDecoder(r)
	decoder.UseNumber()

	return decoder.Decode(dst)
}

func parseDurationSeconds(duration string) (int, error) {
	units := map[byte]int{
		's': 1,
		'm': 60,
		'h': 3600,
		'd': 86400,
		'w': 604800,
	}

	if duration == "" {
		return 0, nil
	}

	unit := duration[len(duration)-1]
	multiplier, ok := units[unit]
	if !ok {
		return 0, fmt.Errorf("unknown duration unit: %c", unit)
	}

	value, err := strconv.Atoi(duration[:len(duration)-1])
	if err != nil {
		return 0, fmt.Errorf("invalid duration value: %s", duration)
	}

	return value * multiplier, nil
}
