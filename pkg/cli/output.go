package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"text/tabwriter"

	"golang.org/x/term"

	"github.com/ethpandaops/panda/pkg/catalog"
)

var outputFormat string

func isJSON() bool {
	return outputFormat == "json"
}

func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return -1
		}

		return r
	}, catalog.Sanitize(s))
}

func cleanStrings(v any) {
	cleanValue(reflect.ValueOf(v))
}

func cleanValue(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			cleanValue(v.Elem())
		}
	case reflect.Interface:
		if v.IsNil() || !v.CanSet() {
			return
		}

		inner := reflect.New(v.Elem().Type()).Elem()
		inner.Set(v.Elem())
		cleanValue(inner)
		v.Set(inner)
	case reflect.String:
		if v.CanSet() {
			v.SetString(catalog.Sanitize(v.String()))
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				cleanValue(v.Field(i))
			}
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			cleanValue(v.Index(i))
		}
	case reflect.Map:
		if v.IsNil() {
			return
		}

		iter := v.MapRange()
		cleaned := reflect.MakeMapWithSize(v.Type(), v.Len())

		for iter.Next() {
			key, value := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
			key.Set(iter.Key())
			value.Set(iter.Value())
			cleanValue(key)
			cleanValue(value)
			cleaned.SetMapIndex(key, value)
		}

		v.Set(cleaned)
	}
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
