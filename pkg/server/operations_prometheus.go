package server

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ethpandaops/panda/pkg/operations"
)

func (s *service) prometheusBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.PrometheusQuery, s.prometheusQuery),
		operations.Bind(operations.PrometheusQueryRange, s.prometheusQueryRange),
		operations.Bind(operations.PrometheusGetLabels, s.prometheusGetLabels),
		operations.Bind(operations.PrometheusGetLabelValues, s.prometheusGetLabelValues),
	}
}

func (s *service) prometheusQuery(ctx context.Context, args operations.PrometheusQueryArgs) (operations.Media, error) {
	params, err := prometheusTimes(map[string]string{"time": args.Time})
	if err != nil {
		return operations.Media{}, err
	}

	params.Set("query", args.Query)

	return s.datasourceGet(ctx, "prometheus", args.Datasource, "/prometheus/api/v1/query", params)
}

func (s *service) prometheusQueryRange(ctx context.Context, args operations.PrometheusQueryRangeArgs) (operations.Media, error) {
	params, err := prometheusTimes(map[string]string{"start": cmp.Or(args.Start, "now-1h"), "end": cmp.Or(args.End, "now")})
	if err != nil {
		return operations.Media{}, err
	}

	step, err := parseDurationSeconds(args.Step)
	if err != nil {
		return operations.Media{}, operations.NewError(http.StatusBadRequest, err.Error())
	}

	params.Set("query", args.Query)
	params.Set("step", strconv.Itoa(step))

	return s.datasourceGet(ctx, "prometheus", args.Datasource, "/prometheus/api/v1/query_range", params)
}

func (s *service) prometheusGetLabels(ctx context.Context, args operations.PrometheusGetLabelsArgs) (operations.Media, error) {
	params, err := prometheusTimes(map[string]string{"start": args.Start, "end": args.End})
	if err != nil {
		return operations.Media{}, err
	}

	return s.datasourceGet(ctx, "prometheus", args.Datasource, "/prometheus/api/v1/labels", params)
}

func (s *service) prometheusGetLabelValues(ctx context.Context, args operations.PrometheusGetLabelValuesArgs) (operations.Media, error) {
	if strings.Trim(args.Label, ".") == "" {
		return operations.Media{}, operations.NewError(http.StatusBadRequest, fmt.Sprintf("label must be a label name, got %q", args.Label))
	}

	params, err := prometheusTimes(map[string]string{"start": args.Start, "end": args.End})
	if err != nil {
		return operations.Media{}, err
	}

	return s.datasourceGet(ctx, "prometheus", args.Datasource, "/prometheus/api/v1/label/"+url.PathEscape(args.Label)+"/values", params)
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
