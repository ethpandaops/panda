package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

func (s *service) prometheusBindings() []operations.Binding {
	return []operations.Binding{
		bindHandler(operations.PrometheusListDatasources, s.handlePrometheusListDatasources),
		operations.Bind(operations.PrometheusQuery, s.prometheusQuery),
		operations.Bind(operations.PrometheusQueryRange, s.prometheusQueryRange),
		operations.Bind(operations.PrometheusGetLabels, s.prometheusGetLabels),
		operations.Bind(operations.PrometheusGetLabelValues, s.prometheusGetLabelValues),
	}
}

func (s *service) handlePrometheusListDatasources(w http.ResponseWriter, r *http.Request) {
	view, err := s.view(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}

	items := make([]listItem, 0)
	for _, info := range view.ofType("prometheus") {
		items = append(items, listItem{
			Name:        info.Name,
			Description: info.Description,
			URL:         info.Metadata["url"],
			Type:        info.Type,
		})
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{"datasources": items},
	})
}

func (s *service) prometheusQuery(ctx context.Context, args operations.PrometheusQueryArgs) (operations.PrometheusQueryResult, error) {
	params, err := prometheusTimes(map[string]string{"time": args.Time})
	if err != nil {
		return operations.PrometheusQueryResult{}, err
	}

	params.Set("query", args.Query)

	return prometheusGet[operations.PrometheusQueryData](ctx, s, args.Datasource, "/prometheus/api/v1/query", params)
}

func (s *service) prometheusQueryRange(ctx context.Context, args operations.PrometheusQueryRangeArgs) (operations.PrometheusQueryResult, error) {
	params, err := prometheusTimes(map[string]string{"start": cmp.Or(args.Start, "now-1h"), "end": cmp.Or(args.End, "now")})
	if err != nil {
		return operations.PrometheusQueryResult{}, err
	}

	step, err := parseDurationSeconds(args.Step)
	if err != nil {
		return operations.PrometheusQueryResult{}, operations.NewError(http.StatusBadRequest, err.Error())
	}

	params.Set("query", args.Query)
	params.Set("step", strconv.Itoa(step))

	return prometheusGet[operations.PrometheusQueryData](ctx, s, args.Datasource, "/prometheus/api/v1/query_range", params)
}

func (s *service) prometheusGetLabels(ctx context.Context, args operations.PrometheusGetLabelsArgs) (operations.PrometheusLabels, error) {
	params, err := prometheusTimes(map[string]string{"start": args.Start, "end": args.End})
	if err != nil {
		return operations.PrometheusLabels{}, err
	}

	return prometheusGet[[]string](ctx, s, args.Datasource, "/prometheus/api/v1/labels", params)
}

func (s *service) prometheusGetLabelValues(ctx context.Context, args operations.PrometheusGetLabelValuesArgs) (operations.PrometheusLabels, error) {
	if strings.Trim(args.Label, ".") == "" {
		return operations.PrometheusLabels{}, operations.NewError(http.StatusBadRequest, fmt.Sprintf("label must be a label name, got %q", args.Label))
	}

	params, err := prometheusTimes(map[string]string{"start": args.Start, "end": args.End})
	if err != nil {
		return operations.PrometheusLabels{}, err
	}

	return prometheusGet[[]string](ctx, s, args.Datasource, "/prometheus/api/v1/label/"+url.PathEscape(args.Label)+"/values", params)
}

func prometheusTimes(times map[string]string) (url.Values, error) {
	params := url.Values{}
	now := time.Now().UTC()

	for name, value := range times {
		if value == "" {
			continue
		}

		parsed, err := parsePrometheusTime(value, now)
		if err != nil {
			return nil, operations.NewError(http.StatusBadRequest, fmt.Sprintf("%s: %v", name, err))
		}

		params.Set(name, parsed)
	}

	return params, nil
}

func prometheusGet[D any](ctx context.Context, s *service, datasource, path string, params url.Values) (operations.PrometheusResponse[D], error) {
	var result operations.PrometheusResponse[D]

	if len(params) > 0 {
		path += "?" + params.Encode()
	}

	body, status, _, err := s.proxyDatasourceRequest(ctx, "prometheus", datasource, http.MethodGet, path, nil,
		http.Header{handlers.DatasourceHeader: []string{datasource}})
	if err != nil {
		return result, operations.NewError(status, err.Error())
	}

	succeeded := status >= 200 && status < 300

	var answer struct {
		Status    string `json:"status"`
		ErrorType string `json:"errorType"`
		Error     string `json:"error"`
	}

	switch {
	case json.Unmarshal(body, &answer) != nil || answer.Status == "":
		if succeeded {
			return result, operations.NewError(http.StatusBadGateway, "Prometheus answered with something other than its API's JSON")
		}

		return result, operations.NewError(status, strings.TrimSpace(string(body)))
	case answer.Status != "success":
		if succeeded {
			status = http.StatusBadGateway
		}

		return result, operations.NewError(status, fmt.Sprintf("Prometheus: %s: %s", answer.ErrorType, answer.Error))
	case !succeeded:
		return result, operations.NewError(http.StatusBadGateway, fmt.Sprintf("Prometheus answered success with HTTP %d", status))
	}

	result, err = operations.DecodeResult[operations.PrometheusResponse[D]](body)
	if err != nil {
		return result, operations.NewError(http.StatusBadGateway, fmt.Sprintf("Prometheus answered with something other than %T: %v", result.Data, err))
	}

	return result, nil
}

func parsePrometheusTime(value string, now time.Time) (string, error) {
	if value == "" {
		return "", nil
	}

	if value == "now" {
		return strconv.FormatInt(now.Unix(), 10), nil
	}

	if strings.HasPrefix(value, "now-") {
		seconds, err := parseDurationSeconds(strings.TrimPrefix(value, "now-"))
		if err != nil {
			return "", err
		}

		return strconv.FormatInt(now.Add(-time.Duration(seconds)*time.Second).Unix(), 10), nil
	}

	if intValue, err := strconv.ParseInt(value, 10, 64); err == nil {
		return strconv.FormatInt(intValue, 10), nil
	}

	if floatValue, err := strconv.ParseFloat(value, 64); err == nil {
		return strconv.FormatInt(int64(floatValue), 10), nil
	}

	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return "", fmt.Errorf("cannot parse time %q: %w", value, err)
	}

	return strconv.FormatInt(parsed.Unix(), 10), nil
}
