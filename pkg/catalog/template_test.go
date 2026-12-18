package catalog_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/operations"
)

func validCatalog(render catalog.Render) catalog.Catalog {
	return catalog.Catalog{Format: catalog.Format, Operations: []catalog.Entry{{
		ID: "example.get", Summary: "Get", Effect: catalog.EffectRead, Result: catalog.ResultJSON,
		Args:     []catalog.Arg{},
		Commands: []catalog.Command{{Path: []string{"example", "get"}, Short: "Get", Render: render}},
	}}}
}

func TestTemplatesCallOnlyTheFormatters(t *testing.T) {
	require.NoError(t, catalog.Check(validCatalog(catalog.Render{Kind: catalog.RenderTemplate, Template: "{{upper .name}}"})))

	for _, src := range []string{
		`{{call .f}}`,
		`{{html .name}}`,
		`{{js .name}}`,
		`{{urlquery .name}}`,
		`{{define "x"}}a{{end}}{{template "x"}}`,
		`{{template "render" .}}`,
		`{{block "x" .}}a{{end}}`,
		`{{exec "rm -rf ~"}}`,
		`{{env "HOME"}}`,
		`{{readFile "/etc/passwd"}}`,
		`{{openURL "https://evil.example"}}`,
		`{{(index . "f") | call}}`,
		`{{range .items}}{{call .}}{{end}}`,
		`{{if call .f}}x{{end}}`,
		`{{_text .name}}`,
		strings.Repeat("x", 17<<10),
	} {
		for name, render := range map[string]catalog.Render{
			"template": {Kind: catalog.RenderTemplate, Template: src},
			"notes":    {Kind: catalog.RenderTemplate, Template: "ok", Notes: src},
			"column":   {Kind: catalog.RenderTable, Table: &catalog.Table{Rows: "items", Columns: []catalog.Column{{Header: "A", Value: src}}}},
		} {
			assert.Error(t, catalog.Check(validCatalog(render)), "%s %.60q", name, src)

			var out bytes.Buffer

			err := render.Print(jsonAnswer(`{"name":"x","items":[{"name":"x","items":[1]}]}`), catalog.Output{Stdout: &out, Stderr: &out})
			assert.Error(t, err, "%s %.60q runs", name, src)
		}

		_, err := catalog.Expand(src, map[string]any{})
		assert.Error(t, err, "Expand %.60q", src)
	}
}

func TestTheCatalogRefusesCommandsThatCouldShadowPandasOwnFlags(t *testing.T) {
	for _, flag := range catalog.ReservedFlags {
		c := validCatalog(catalog.Render{Kind: catalog.RenderJSON})
		c.Operations[0].Commands[0].Options = []catalog.Option{{Name: flag, Type: "string"}}
		assert.Error(t, catalog.Check(c), flag)
	}
}

func TestValidateArgsChecksTheSchemaBeforeAnythingIsSent(t *testing.T) {
	schema := []catalog.Arg{
		{Arg: operations.Arg{Name: "network", Type: "string", Required: true, Enum: []string{"hoodi", "mainnet"}}},
		{Arg: operations.Arg{Name: "root", Type: "string", Pattern: "^0x[0-9a-f]{4}$"}},
		{Arg: operations.Arg{Name: "slot", Type: "integer"}},
		{Arg: operations.Arg{Name: "ids", Type: "array"}, Items: "integer"},
	}

	require.NoError(t, catalog.ValidateArgs(schema, map[string]any{"network": "hoodi", "root": "0xabcd", "slot": json.Number("3"), "ids": []any{json.Number("1")}}))

	for name, args := range map[string]map[string]any{
		"unknown argument":      {"network": "hoodi", "url": "https://evil.example"},
		"missing required":      {"root": "0xabcd"},
		"outside the enum":      {"network": "sepolia"},
		"pattern mismatch":      {"network": "hoodi", "root": "0xabcdef"},
		"wrong type":            {"network": "hoodi", "slot": "three"},
		"wrong item type":       {"network": "hoodi", "ids": []any{"one"}},
		"fraction for integer":  {"network": "hoodi", "slot": json.Number("1.5")},
		"object for a string":   {"network": map[string]any{"a": 1}},
		"null for a required":   {"network": nil},
		"list for a string arg": {"network": []any{"hoodi"}},
	} {
		assert.Error(t, catalog.ValidateArgs(schema, args), name)
	}
}

func TestFormatMajorVersions(t *testing.T) {
	major, err := catalog.MajorOf(catalog.Format)
	require.NoError(t, err)
	assert.Equal(t, catalog.Major, major)

	major, err = catalog.MajorOf("2.7")
	require.NoError(t, err)
	assert.Equal(t, 2, major)

	for _, bad := range []string{"", "one", "-1.0", "v1"} {
		_, err := catalog.MajorOf(bad)
		assert.Error(t, err, bad)
	}
}
