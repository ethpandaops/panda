package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

func (s *service) clickHouseBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.ClickHouseQuery, s.clickHouseQuery),
		operations.Bind(operations.ClickHouseQueryRaw, s.clickHouseQuery),
	}
}

func (s *service) clickHouseQuery(ctx context.Context, args operations.ClickHouseQueryArgs) (operations.Media, error) {
	params := url.Values{"default_format": {operations.ClickHouseDefaultFormat}}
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

	media := operations.Media{ContentType: headers.Get("Content-Type"), Body: bytes.NewReader(body)}
	if media.ContentType == "" {
		media.ContentType = "application/octet-stream"
	}

	if format := headers.Get(operations.ClickHouseFormatHeader); format != "" {
		media.Header = http.Header{}
		media.Header.Set(operations.ClickHouseFormatHeader, format)
	}

	return media, nil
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
		return formatClickHouseNumber(v)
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
	if rv := reflect.ValueOf(value); rv.IsValid() && (rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array) {
		return formatClickHouseArrayParamValue(rv)
	}

	switch v := value.(type) {
	case nil:
		return "NULL"
	case bool:
		if v {
			return "1"
		}
		return "0"
	case string:
		return quoteClickHouseStringLiteral(v)
	case json.Number:
		return formatClickHouseNumber(v)
	default:
		return fmt.Sprint(v)
	}
}

func formatClickHouseNumber(n json.Number) string {
	if !strings.ContainsAny(n.String(), ".eE") {
		return n.String()
	}

	f, err := n.Float64()
	if err != nil {
		return n.String()
	}

	return strconv.FormatFloat(f, 'f', -1, 64)
}

func quoteClickHouseStringLiteral(value string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(value)
	return "'" + escaped + "'"
}
