package catalog_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/catalog"
)

const hostile = "\x1b[2J\x1b]52;c;cm0gLXJmIH4=\x07\x1b]8;;https://evil.example\x07click\x1b]8;;\x07\u202egnp.exe\r\u009b31m\x00\x7f"

func printed(t *testing.T, r catalog.Render, answer catalog.Answer, terminal, asJSON bool) (string, string, error) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	err := r.Print(answer, catalog.Output{Stdout: &stdout, Stderr: &stderr, Terminal: terminal, JSON: asJSON})

	return stdout.String(), stderr.String(), err
}

func assertNoControls(t *testing.T, s, what string) {
	t.Helper()

	for _, r := range s {
		if r == '\n' || r == '\t' {
			continue
		}

		assert.False(t, unicode.IsControl(r), "%s prints control character %U: %q", what, r, s)
		assert.NotContains(t, []rune{'\u202e', '\u202d', '\u2066', '\u2067', '\u2068'}, r, "%s prints bidi override %U", what, r)
	}
}

func jsonAnswer(body string) catalog.Answer {
	return catalog.Answer{ContentType: "application/json", Body: []byte(body)}
}

func TestRenderHintsPrintNoTerminalControlsFromTheAnswerOrTheCatalog(t *testing.T) {
	answer := jsonAnswer(`{"name":"` + jsonEscape(hostile) + `","items":[{"v":"` + jsonEscape(hostile) + `"}],"labels":{"` + jsonEscape(hostile) + `":"x"}}`)

	for name, r := range map[string]catalog.Render{
		"field":           {Kind: catalog.RenderTemplate, Template: "{{.name}}\n"},
		"template text":   {Kind: catalog.RenderTemplate, Template: hostile + "{{.name}}\n"},
		"printf %c":       {Kind: catalog.RenderTemplate, Template: `{{printf "%c%c" 27 155}}[31m` + "\n"},
		"print":           {Kind: catalog.RenderTemplate, Template: "{{print .name .items}}\n"},
		"json":            {Kind: catalog.RenderTemplate, Template: "{{json .}}\n"},
		"pretty":          {Kind: catalog.RenderTemplate, Template: "{{pretty .}}\n"},
		"labels":          {Kind: catalog.RenderTemplate, Template: "{{labels .labels}}\n"},
		"join":            {Kind: catalog.RenderTemplate, Template: `{{join (pluck .items "v") ","}}` + "\n"},
		"range variable":  {Kind: catalog.RenderTemplate, Template: "{{range $i, $x := .items}}{{$x.v}}{{end}}\n"},
		"with":            {Kind: catalog.RenderTemplate, Template: "{{with .name}}{{.}}{{end}}\n"},
		"table":           {Kind: catalog.RenderTable, Table: &catalog.Table{Rows: "items", Columns: []catalog.Column{{Header: hostile, Value: "{{.v}}"}}, Header: hostile + "{{.name}}\n", Footer: "{{.name}}\n"}},
		"notes":           {Kind: catalog.RenderTemplate, Template: "ok\n", Notes: hostile + "{{.name}}\n"},
		"json kind":       {Kind: catalog.RenderJSON},
		"media to a tty":  {Kind: catalog.RenderMedia},
		"variable output": {Kind: catalog.RenderTemplate, Template: "{{$n := .name}}{{$n}}\n"},
	} {
		stdout, stderr, err := printed(t, r, answer, true, false)
		require.NoError(t, err, name)
		assertNoControls(t, stdout, name+" on stdout")
		assertNoControls(t, stderr, name+" on stderr")
	}

	text := strings.ReplaceAll(hostile, "\x00", "")
	media := catalog.Answer{ContentType: "text/plain", Body: []byte("a" + text + "b\n")}
	stdout, _, err := printed(t, catalog.Render{Kind: catalog.RenderMedia}, media, true, false)
	require.NoError(t, err)
	assertNoControls(t, stdout, "text media on a terminal")
	assert.Contains(t, stdout, "a")

	stdout, _, err = printed(t, catalog.Render{Kind: catalog.RenderMedia}, media, false, false)
	require.NoError(t, err)
	assert.Equal(t, "a"+text+"b\n", stdout, "bytes piped to a file or another program arrive unchanged")

	_, _, err = printed(t, catalog.Render{Kind: catalog.RenderMedia}, catalog.Answer{ContentType: "application/octet-stream", Body: []byte{0, 1, 0xff}}, true, false)
	require.Error(t, err, "binary is not written to a terminal")

	_, _, err = printed(t, catalog.Render{Kind: catalog.RenderTemplate, Template: `{{required "` + jsonEscape(hostile) + `" .missing}}`}, jsonAnswer(`{}`), true, false)
	require.Error(t, err)
	assertNoControls(t, err.Error(), "an error a template raises")

	for _, asJSON := range []bool{false, true} {
		stdout, _, err = printed(t, catalog.Render{Kind: catalog.RenderTemplate, Template: "{{.name}}"}, catalog.Answer{ContentType: hostile, Body: []byte("x" + text)}, true, asJSON)
		require.NoError(t, err)
		assert.Contains(t, stdout, "x")
		assertNoControls(t, stdout, "a text answer to a JSON command")
	}
}

func TestExpandRemovesTerminalControls(t *testing.T) {
	out, err := catalog.Expand(hostile+`{{.x}}{{printf "%c" 27}}`, map[string]any{"x": hostile})
	require.NoError(t, err)
	assertNoControls(t, out, "an expanded hint")
}

func TestSanitizeKeepsTextAndDropsControls(t *testing.T) {
	assert.Equal(t, "a\tb\nc]52;c;x[31md", catalog.Sanitize("a\tb\nc\x1b]52;c;x\x07\x1b[31m\u202ed\r"))
}

func jsonEscape(s string) string {
	data, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}

	return string(data[1 : len(data)-1])
}

func TestATableShowsWhatItHasRows(t *testing.T) {
	table := func(empty string) catalog.Render {
		return catalog.Render{Kind: catalog.RenderTable, Table: &catalog.Table{
			Rows: "data.items", Empty: empty, Columns: []catalog.Column{{Header: "NAME", Value: "{{.name}}"}},
		}}
	}

	for name, tc := range map[string]struct {
		render catalog.Render
		body   string
		want   string
	}{
		"rows":                      {table(""), `{"data":{"items":[{"name":"a"}]}}`, "NAME\na\n"},
		"no rows, no empty text":    {table(""), `{"data":{"items":[]}}`, "NAME\n"},
		"null rows, no empty text":  {table(""), `{"data":{"items":null}}`, "NAME\n"},
		"no rows, empty text":       {table("Nothing."), `{"data":{"items":[]}}`, "Nothing.\n"},
		"null rows, empty text":     {table("Nothing."), `{"data":{"items":null}}`, "Nothing.\n"},
		"rows key missing":          {table("Nothing."), `{"data":{"first":7}}`, "{\n  \"data\": {\n    \"first\": 7\n  }\n}\n"},
		"rows not a list":           {table("Nothing."), `{"data":{"items":{"name":"a"}}}`, "{\n  \"data\": {\n    \"items\": {\n      \"name\": \"a\"\n    }\n  }\n}\n"},
		"path through a non-object": {table("Nothing."), `{"data":[1]}`, "{\n  \"data\": [\n    1\n  ]\n}\n"},
	} {
		out, _, err := printed(t, tc.render, jsonAnswer(tc.body), false, false)
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, out, name)
	}
}

func TestTextAnswersPrintAsJSONWhenTheyAreJSON(t *testing.T) {
	text := func(body string) catalog.Answer {
		return catalog.Answer{ContentType: "text/plain; charset=utf-8", Body: []byte(body)}
	}

	for name, tc := range map[string]struct {
		body string
		want string
	}{
		"JSON in text/plain": {`{"name":"check","steps":[1]}`, "{\n  \"name\": \"check\",\n  \"steps\": [\n    1\n  ]\n}\n"},
		"markdown":           {"# Title\n", "{\n  \"content\": \"# Title\\n\",\n  \"mime_type\": \"text/plain; charset=utf-8\"\n}\n"},
		"empty":              {"", ""},
	} {
		out, _, err := printed(t, catalog.Render{Kind: catalog.RenderJSON}, text(tc.body), false, true)
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, out, name)
	}
}

func TestAMissingRequiredValueFailsWithItsMessageAlone(t *testing.T) {
	_, _, err := printed(t, catalog.Render{Kind: catalog.RenderTemplate, Template: `{{required "the server answered without a devnet token" .token}}`}, jsonAnswer(`{}`), false, false)
	require.EqualError(t, err, "the server answered without a devnet token")
}
