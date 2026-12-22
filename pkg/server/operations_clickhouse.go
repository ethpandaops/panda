package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

func (s *service) clickHouseBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.ClickHouseQuery, s.clickHouseQuery),
	}
}

func (s *service) clickHouseQuery(ctx context.Context, args operations.ClickHouseQueryArgs) (operations.Media, error) {
	params := url.Values{
		"default_format": {cmp.Or(args.Format, "TabSeparatedWithNames")},
		"output_format_json_quote_64bit_integers": {"0"},
	}
	for key, value := range args.Parameters {
		params.Set("param_"+key, formatClickHouseParamValue(value))
	}

	body, status, headers, err := s.proxyDatasourceRequest(
		ctx,
		"clickhouse",
		args.Datasource,
		http.MethodPost,
		"/clickhouse/?"+params.Encode(),
		strings.NewReader(args.SQL),
		http.Header{
			handlers.DatasourceHeader: []string{args.Datasource},
			"Content-Type":            []string{"text/plain"},
		},
	)
	if err != nil {
		return operations.Media{}, operations.NewError(status, err.Error())
	}

	if status < 200 || status >= 300 {
		return operations.Media{}, operations.NewError(status, strings.TrimSpace(string(body)))
	}

	return operations.Media{ContentType: cmp.Or(headers.Get("Content-Type"), "application/octet-stream"), Body: bytes.NewReader(body)}, nil
}

func formatClickHouseParamValue(value any) string {
	if rv := reflect.ValueOf(value); rv.IsValid() && (rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array) {
		return formatClickHouseArrayParamValue(rv)
	}

	switch v := value.(type) {
	case nil:
		return `\N`
	case bool:
		if v {
			return "1"
		}
		return "0"
	case json.Number:
		return formatClickHouseNumber(v.String())
	default:
		return fmt.Sprint(v)
	}
}

func formatClickHouseArrayParamValue(values reflect.Value) string {
	items := make([]string, 0, values.Len())
	for i := 0; i < values.Len(); i++ {
		items = append(items, formatClickHouseArrayLiteral(values.Index(i).Interface()))
	}

	return "[" + strings.Join(items, ",") + "]"
}

func formatClickHouseArrayLiteral(value any) string {
	switch v := value.(type) {
	case nil:
		return "NULL"
	case string:
		return quoteClickHouseStringLiteral(v)
	default:
		return formatClickHouseParamValue(value)
	}
}

func formatClickHouseNumber(s string) string {
	const (
		maxLength      = 128
		maxZeroPadding = 324
	)

	if len(s) > maxLength || !strings.ContainsAny(s, ".eE") {
		return s
	}

	d, err := decimal.NewFromString(s)
	if err != nil || d.Exponent() > maxZeroPadding || int(d.Exponent()) < -len(s)-maxZeroPadding {
		return s
	}

	if d.IsZero() && strings.HasPrefix(s, "-") {
		return "-0"
	}

	return d.String()
}

func quoteClickHouseStringLiteral(value string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(value)
	return "'" + escaped + "'"
}
