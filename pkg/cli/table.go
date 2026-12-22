package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
)

type tableHint = serviceapi.Table

const maxTableColumns = 8

// printJSONTable prints a JSON answer that is mostly one list of objects as a
// table of the list's scalar fields, and names the fields it leaves out. It
// reports whether it printed the answer.
func printJSONTable(body []byte, hint *tableHint) bool {
	var (
		rows    []json.RawMessage
		member  string
		columns []string
	)

	if hint != nil {
		rows, columns = hintedRows(body, hint.Rows), hint.Columns
		member = strings.Join(hint.Rows[:min(1, len(hint.Rows))], "")
	} else {
		rows, member = tableRows(body, 2)
	}

	size := 0
	for _, row := range rows {
		size += len(row)
	}

	if len(rows) == 0 || (hint == nil && size < len(body)/2) {
		return false
	}

	hidden := slices.DeleteFunc(objectKeys(rows[0]), func(name string) bool { return slices.Contains(columns, name) })

	if hint == nil {
		var first map[string]any

		_ = json.Unmarshal(rows[0], &first)

		hidden = slices.DeleteFunc(hidden, func(name string) bool {
			switch first[name].(type) {
			case map[string]any, []any:
				return false
			}

			if len(columns) == maxTableColumns {
				return false
			}

			columns = append(columns, name)

			return true
		})
	}

	if len(columns) == 0 {
		return false
	}

	headers := make([]string, len(columns))
	for i, column := range columns {
		headers[i] = strings.ToUpper(column)
	}

	cells := make([][]string, 0, len(rows))

	for _, row := range rows {
		var object map[string]any

		decoder := json.NewDecoder(bytes.NewReader(row))
		decoder.UseNumber()

		if decoder.Decode(&object) != nil {
			return false
		}

		line := make([]string, len(columns))
		for i, column := range columns {
			line[i] = tableCell(object[column])
		}

		cells = append(cells, line)
	}

	printTable(headers, cells)

	hidden = append(hidden, slices.DeleteFunc(objectKeys(body), func(name string) bool { return name == member })...)

	if len(hidden) > 0 {
		fmt.Fprintf(os.Stderr, "Not shown: %s. -o json prints the whole answer.\n", printable(strings.Join(hidden, ", ")))
	}

	return true
}

func hintedRows(body json.RawMessage, path []string) []json.RawMessage {
	for _, name := range path {
		var object map[string]json.RawMessage
		if json.Unmarshal(body, &object) != nil {
			return nil
		}

		body = object[name]
	}

	rows, _ := tableRows(body, 0)

	return rows
}

// tableRows finds the one list of objects in an answer: the answer itself, its
// data, or the only member that is one. member names the top-level field that
// holds it.
func tableRows(body json.RawMessage, depth int) (rows []json.RawMessage, member string) {
	var list []json.RawMessage
	if json.Unmarshal(body, &list) == nil {
		if len(list) == 0 || objectKeys(list[0]) == nil {
			return nil, ""
		}

		return list, ""
	}

	var object map[string]json.RawMessage
	if depth == 0 || json.Unmarshal(body, &object) != nil {
		return nil, ""
	}

	if data, ok := object["data"]; ok {
		rows, _ = tableRows(data, depth-1)

		return rows, "data"
	}

	for name, value := range object {
		found, _ := tableRows(value, 0)
		if found != nil && rows != nil {
			return nil, ""
		}

		if found != nil {
			rows, member = found, name
		}
	}

	return rows, member
}

func objectKeys(raw json.RawMessage) []string {
	decoder := json.NewDecoder(bytes.NewReader(raw))

	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil
	}

	keys := []string{}

	for decoder.More() {
		key, _ := decoder.Token()

		var skipped json.RawMessage
		if decoder.Decode(&skipped) != nil {
			return nil
		}

		name, _ := key.(string)
		keys = append(keys, name)
	}

	return keys
}

func tableCell(value any) string {
	switch v := value.(type) {
	case nil:
		return "-"
	case map[string]any, []any:
		encoded, _ := json.Marshal(v)

		return string(encoded)
	default:
		text := printable(strings.Join(strings.Fields(fmt.Sprint(v)), " "))
		if text == "" {
			return "-"
		}

		return text
	}
}
