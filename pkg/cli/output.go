package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"unicode"

	"golang.org/x/term"

	"github.com/ethpandaops/panda/pkg/catalog"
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
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshaling JSON: %w", err)
	}

	return printJSONBytes(data)
}

func printJSONBytes(data []byte) error {
	return catalog.Render{Kind: catalog.RenderJSON}.Print(catalog.Answer{ContentType: "application/json", Body: data}, stdoutOutput(nil))
}

func stdoutOutput(options map[string]any) catalog.Output {
	return catalog.Output{
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
		JSON:     isJSON(),
		Terminal: term.IsTerminal(int(os.Stdout.Fd())),
		Options:  options,
	}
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
