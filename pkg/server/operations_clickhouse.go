package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
	"github.com/ethpandaops/panda/pkg/types"
)

func (s *service) handleClickHouseOperation(operationID string, w http.ResponseWriter, r *http.Request) bool {
	switch operationID {
	case "clickhouse.list_datasources":
		s.handleClickHouseListDatasources(w, r)
	case "clickhouse.query", "clickhouse.query_raw":
		s.handleClickHouseQuery(operationID, w, r)
	default:
		return false
	}

	return true
}

func (s *service) handleClickHouseListDatasources(w http.ResponseWriter, r *http.Request) {
	view, err := s.view(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}

	items := make([]listItem, 0)
	for _, info := range view.ofType("clickhouse") {
		item := listItem{
			Name:        info.Name,
			Description: info.Description,
			URL:         info.Metadata["url"],
			Type:        info.Type,
		}

		extra := make(map[string]any, 2)

		if database := info.Metadata["database"]; database != "" {
			extra["database"] = database
		}

		// Dataset bindings ride along so callers can resolve dataset
		// placement (e.g. the {db} convention).
		if len(info.Contents) > 0 {
			datasets := make([]map[string]any, 0, len(info.Contents))
			for _, b := range info.Contents {
				d := map[string]any{"dataset": b.Dataset}
				if len(b.Params) > 0 {
					d["params"] = b.Params
				}

				if b.Notes != "" {
					d["notes"] = b.Notes
				}

				datasets = append(datasets, d)
			}

			extra["datasets"] = datasets
		}

		if len(extra) > 0 {
			item.Extra = extra
		}

		items = append(items, item)
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{"datasources": items},
	})
}

func (s *service) handleClickHouseQuery(operationID string, w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	datasource, err := requiredStringArg(req.Args, "datasource")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	sql, err := requiredStringArg(req.Args, "sql")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	params := url.Values{"default_format": {"TabSeparatedWithNames"}}
	if format, err := clickHouseOutputFormatOrDefault(operationID, req.Args); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	} else if format != "" {
		params.Set("default_format", format)
		switch format {
		case "Parquet":
			// FixedString hash columns (block_root, pubkeys, tx hashes)
			// otherwise arrive as untyped fixed byte arrays, which pandas
			// reads as bytes and duckdb as BLOB — string is the useful type.
			params.Set("output_format_parquet_fixed_string_as_fixed_byte_array", "0")
		case "ArrowStream":
			params.Set("output_format_arrow_fixed_string_as_fixed_byte_array", "0")
		}
	}
	for key, value := range optionalMapArg(req.Args, "parameters") {
		params.Set("param_"+key, formatClickHouseParamValue(value))
	}

	body, status, headers, err := s.proxyDatasourceRequest(
		r.Context(),
		"clickhouse",
		datasource,
		http.MethodPost,
		"/clickhouse/?"+params.Encode(),
		strings.NewReader(sql),
		http.Header{
			handlers.DatasourceHeader: []string{datasource},
			"Content-Type":            []string{"text/plain"},
		},
	)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	if status < 200 || status >= 300 {
		writeAPIError(w, status, clickHouseErrorBody(string(body)))
		return
	}

	writePassthroughResponse(w, http.StatusOK, headers.Get("Content-Type"), body)
}

// clickHouseErrorBody strips partial binary output from an error body: when
// ClickHouse fails mid-stream, the response starts with the binary rows
// written so far (Parquet/Arrow) and the exception text follows. The
// exception is the message; the binary prefix is terminal noise.
func clickHouseErrorBody(body string) string {
	trimmed := strings.TrimSpace(body)
	if idx := strings.LastIndex(trimmed, "Code: "); idx > 0 {
		return trimmed[idx:]
	}
	return trimmed
}

// clickHouseOutputFormatOrDefault validates the optional format argument and
// returns the default_format to request upstream. An empty result means the
// default (TabSeparatedWithNames).
func clickHouseOutputFormatOrDefault(operationID string, args map[string]any) (string, error) {
	format := optionalStringArg(args, "format")
	if format == "" {
		return "", nil
	}
	if operationID == "clickhouse.query_raw" {
		return "", fmt.Errorf("clickhouse.query_raw requires TabSeparatedWithNames; format applies to clickhouse.query only")
	}
	if !types.IsValidClickHouseOutputFormat(format) {
		return "", fmt.Errorf("unsupported format %q; supported: %s", format, types.ClickHouseOutputFormatList())
	}
	return format, nil
}

// formatClickHouseParamValue renders a parameter value in the escaped text
// form ClickHouse's param_ URL parsing expects. JSON decoding turns every
// number into float64, and %v switches to scientific notation at 1e6 — which
// breaks {slot:UInt64}-style placeholders for every slot, epoch, and Unix
// timestamp above it — so integral floats format positionally.
func formatClickHouseParamValue(value any) string {
	if rv := reflect.ValueOf(value); rv.IsValid() && (rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array) {
		return formatClickHouseArrayParamValue(rv)
	}

	switch v := value.(type) {
	case nil:
		// ClickHouse's text form for NULL; an empty string fails
		// Nullable(...) parameter parsing.
		return `\N`
	case bool:
		if v {
			return "1"
		}
		return "0"
	case json.Number:
		return v.String()
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32)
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
		// Array(Bool)'s text form is [true,false]; [1,0] fails to parse.
		if v {
			return "true"
		}
		return "false"
	case string:
		return quoteClickHouseStringLiteral(v)
	case json.Number:
		return v.String()
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32)
	default:
		return fmt.Sprint(v)
	}
}

func quoteClickHouseStringLiteral(value string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(value)
	return "'" + escaped + "'"
}
