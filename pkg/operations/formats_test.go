package operations

import (
	"encoding/json"
	"flag"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const formatsFile = "formats.txt"

var updateFormats = flag.Bool("update", false, "rewrite "+formatsFile+" from the declared operations")

func TestFormatsStayCompatible(t *testing.T) {
	current := formats()

	if *updateFormats {
		require.NoError(t, os.WriteFile(formatsFile, []byte(strings.Join(current, "\n")+"\n"), 0o600))
	}

	data, err := os.ReadFile(formatsFile)
	require.NoError(t, err)

	locked := strings.Split(strings.TrimSpace(string(data)), "\n")

	for _, line := range locked {
		optional := strings.TrimSuffix(line, " required")
		assert.True(t, slices.Contains(current, line) || slices.Contains(current, optional), "breaks callers, gone or changed: %s", line)
	}

	for _, line := range current {
		id, _, _ := strings.Cut(line, " ")
		if slices.Contains(locked, id) && strings.HasSuffix(line, " required") {
			assert.True(t, slices.Contains(locked, line), "breaks callers, newly required: %s", line)
		}
	}
}

func formats() []string {
	var lines []string

	for _, d := range Declared() {
		lines = append(lines, d.ID)

		for _, arg := range d.Args {
			line := d.ID + " argument " + arg.Name + " " + arg.Type
			if arg.Items != "" {
				line += " of " + arg.Items
			}

			if arg.Required {
				line += " required"
			}

			lines = append(lines, line)
		}

		if d.result != reflect.TypeFor[Media]() {
			lines = append(lines, answerFields(d.ID+" answer ", d.result)...)
		}
	}

	slices.Sort(lines)

	return lines
}

func answerFields(path string, t reflect.Type) []string {
	switch {
	case t == reflect.TypeFor[time.Time](), t == reflect.TypeFor[json.RawMessage]():
		return []string{path + " " + outlineType(t)}
	case t.Kind() == reflect.Pointer:
		return answerFields(path, t.Elem())
	case t.Kind() == reflect.Slice:
		return answerFields(path+"[]", t.Elem())
	case t.Kind() == reflect.Map:
		return answerFields(path+"{}", t.Elem())
	case t.Kind() != reflect.Struct:
		return []string{path + " " + outlineType(t)}
	}

	var lines []string

	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "-" {
			lines = append(lines, answerFields(path+"."+name, t.Field(i).Type)...)
		}
	}

	return lines
}
