package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"unicode"

	"golang.org/x/term"
)

var outputFormat string

func isJSON() bool {
	return outputFormat == "json"
}

func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}

		return r
	}, s)
}

var stdoutIsTerminal = func() bool { return term.IsTerminal(int(os.Stdout.Fd())) }

// writeText writes text to stdout unchanged, except that a terminal gets it
// without control characters other than line breaks and tabs.
func writeText(text []byte) error {
	if stdoutIsTerminal() {
		lines := strings.Split(string(text), "\n")
		for i, line := range lines {
			cells := strings.Split(line, "\t")
			for j, cell := range cells {
				cells[j] = printable(cell)
			}

			lines[i] = strings.Join(cells, "\t")
		}

		text = []byte(strings.Join(lines, "\n"))
	}

	_, err := os.Stdout.Write(text)

	return err
}

func printJSON(v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling JSON: %w", err)
	}

	return writeText(append(data, '\n'))
}

func printJSONBytes(data []byte) error {
	var buf bytes.Buffer
	if err := json.Indent(&buf, bytes.TrimSpace(data), "", "  "); err != nil {
		return writeText(append(bytes.Clone(data), '\n'))
	}

	buf.WriteByte('\n')

	return writeText(buf.Bytes())
}

func printTable(headers []string, rows [][]string) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)

	if len(headers) > 0 {
		rows = append([][]string{headers}, rows...)
	}

	for _, row := range rows {
		cells := make([]string, len(row))
		for i, cell := range row {
			cells[i] = printable(cell)
		}

		_, _ = fmt.Fprintln(w, strings.Join(cells, "\t"))
	}

	_ = w.Flush()
}
