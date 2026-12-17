package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/ethpandaops/panda/pkg/operations"
)

var outputFormat string

func isJSON() bool {
	return outputFormat == "json"
}

func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}

		return r
	}, s)
}

func printJSON(v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling JSON: %w", err)
	}

	fmt.Println(string(data))

	return nil
}

func printJSONBytes(data []byte) error {
	var buf bytes.Buffer
	if err := json.Indent(&buf, data, "", "  "); err != nil {
		fmt.Println(string(data))

		return nil
	}

	buf.WriteByte('\n')
	_, err := buf.WriteTo(os.Stdout)

	return err
}

func printTable(headers []string, rows [][]string) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)

	if len(headers) > 0 {
		_, _ = fmt.Fprintln(w, strings.Join(headers, "\t"))
	}

	for _, row := range rows {
		_, _ = fmt.Fprintln(w, strings.Join(row, "\t"))
	}

	_ = w.Flush()
}

func printKeyValue(pairs [][2]string) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)

	for _, pair := range pairs {
		_, _ = fmt.Fprintf(w, "%s:\t%s\n", pair[0], pair[1])
	}

	_ = w.Flush()
}

func printDatasourceList(response *operations.Response) error {
	if isJSON() {
		return printJSON(response)
	}

	data, _ := response.Data.(map[string]any)
	items, _ := data["datasources"].([]any)

	if len(items) == 0 {
		fmt.Println("No datasources found.")

		return nil
	}

	rows := make([][]string, 0, len(items))
	for _, item := range items {
		entry, _ := item.(map[string]any)
		name, _ := entry["name"].(string)
		dsType, _ := entry["type"].(string)
		rows = append(rows, []string{name, dsType})
	}

	sort.Slice(rows, func(i, j int) bool {
		if rows[i][1] != rows[j][1] {
			return rows[i][1] < rows[j][1]
		}

		return rows[i][0] < rows[j][0]
	})

	printTable([]string{"DATASOURCE", "TYPE"}, rows)

	return nil
}

func printListing(response *operations.Response, key, emptyMessage string) error {
	if isJSON() {
		return printJSON(response)
	}

	data, _ := response.Data.(map[string]any)
	items, _ := data[key].([]any)

	if len(items) == 0 {
		fmt.Println(emptyMessage)

		return nil
	}

	rows := make([][]string, 0, len(items))
	showURL := false

	for _, item := range items {
		entry, _ := item.(map[string]any)
		name, _ := entry["name"].(string)
		desc, _ := entry["description"].(string)
		dsType, _ := entry["type"].(string)
		dsURL, _ := entry["url"].(string)

		if desc == "" {
			desc = name
		}

		if dsURL != "" {
			showURL = true
		}

		rows = append(rows, []string{name, desc, dsType, dsURL})
	}

	sort.Slice(rows, func(i, j int) bool {
		return rows[i][0] < rows[j][0]
	})

	headers := []string{"NAME", "DESCRIPTION", "TYPE", "URL"}
	if !showURL {
		headers = headers[:3]
		for i := range rows {
			rows[i] = rows[i][:3]
		}
	}

	printTable(headers, rows)

	return nil
}

func printAPIStringValues(data []byte) error {
	values, err := apiStringValues(data)
	if err != nil {
		return printJSONBytes(data)
	}

	for _, value := range values {
		fmt.Println(value)
	}

	return nil
}

func apiStringValues(data []byte) ([]string, error) {
	var resp struct {
		Data []any `json:"data"`
	}

	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, err
	}

	values := make([]string, 0, len(resp.Data))
	for _, value := range resp.Data {
		values = append(values, fmt.Sprint(value))
	}

	return values, nil
}

func formatLabelSet(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	parts := make([]string, 0, len(keys))

	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%q", k, labels[k]))
	}

	return "{" + strings.Join(parts, ", ") + "}"
}

func nestedMap(value any, key string) map[string]any {
	if key == "" {
		data, _ := value.(map[string]any)
		return data
	}

	data, _ := value.(map[string]any)
	nested, _ := data[key].(map[string]any)

	return nested
}

func intFromAny(value any) int64 {
	switch typed := value.(type) {
	case float64:
		return int64(typed)
	case int:
		return int64(typed)
	case int64:
		return typed
	default:
		return 0
	}
}
