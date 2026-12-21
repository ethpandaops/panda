package catalog_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/catalog"
)

func TestTemplatesCannotBuildMoreThanTheRenderBudget(t *testing.T) {
	doubling := func(step string) string {
		return `{{$x := "0123456789abcdef"}}{{range .n}}{{$x = ` + step + `}}{{end}}done`
	}

	n := make([]string, 23)
	for i := range n {
		n[i] = "0"
	}

	body := fmt.Sprintf(`{"n":[%s],"items":[%s]}`, strings.Join(n, ","), strings.Repeat(`1,`, 99)+`1`)

	for name, src := range map[string]string{
		"print":  doubling(`print $x $x`),
		"printf": doubling(`printf "%s%s" $x $x`),
		"join":   `{{$sep := "0123456789abcdef"}}{{range slice .n 0 16}}{{$sep = print $sep $sep}}{{end}}{{$all := join .items $sep}}done`,
	} {
		_, _, err := printed(t, catalog.Render{Kind: catalog.RenderTemplate, Template: src}, jsonAnswer(body), false, false)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "longer than", name)
	}
}

func TestPrintfRefusesWidthsThatAllocate(t *testing.T) {
	for _, src := range []string{
		`{{printf "%5000d" 1}}`,
		`{{printf "%.5000f" 1.0}}`,
		`{{printf "%*d" 100000000 1}}`,
		`{{printf "%[1]*d" 5000 1}}`,
		`{{printf "%8.[2]*[1]f" 1.5 5000}}`,
	} {
		_, _, err := printed(t, catalog.Render{Kind: catalog.RenderTemplate, Template: src}, jsonAnswer(`{}`), false, false)
		assert.Error(t, err, src)
	}

	out, _, err := printed(t, catalog.Render{Kind: catalog.RenderTemplate, Template: `{{printf "%5d|%.2f|%[1]d" 7 1.5}}`}, jsonAnswer(`{}`), false, false)
	require.NoError(t, err)
	assert.Equal(t, "    7|1.50|7", out)
}

func TestARenderedTableIsBoundedInSize(t *testing.T) {
	catalog.SetRenderLimits(t, 10*time.Second, 1<<20)

	rows := strings.TrimSuffix(strings.Repeat(`{"v":"`+strings.Repeat("x", 1000)+`"},`, 2000), ",")
	table := catalog.Render{Kind: catalog.RenderTable, Table: &catalog.Table{Rows: "items", Columns: []catalog.Column{{Header: "V", Value: "{{.v}}"}}}}

	_, _, err := printed(t, table, jsonAnswer(`{"items":[`+rows+`]}`), false, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "longer than")

	_, _, err = printed(t, table, jsonAnswer(`{"items":[{"v":"x"}]}`), false, false)
	require.NoError(t, err)
}

func TestOneDeadlineCoversEveryTemplateOfARender(t *testing.T) {
	item := `{"loop":[` + strings.TrimSuffix(strings.Repeat("0,", 20000), ",") + `]}`
	table := func(rows int) catalog.Answer {
		return jsonAnswer(`{"items":[` + strings.TrimSuffix(strings.Repeat(item+",", rows), ",") + `]}`)
	}
	render := catalog.Render{Kind: catalog.RenderTable, Table: &catalog.Table{Rows: "items", Columns: []catalog.Column{{Header: "A", Value: `{{range .loop}}{{end}}`}}}}

	var cell time.Duration

	for range 3 {
		start := time.Now()
		_, _, err := printed(t, render, table(1), false, false)
		require.NoError(t, err)
		cell = max(cell, time.Since(start))
	}

	catalog.SetRenderLimits(t, 3*cell, 64<<20)

	_, _, err := printed(t, render, table(30), false, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "took longer than")
}
