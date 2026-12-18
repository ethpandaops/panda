package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/types"
)

func prometheusService(t *testing.T, transport *recordingTransport) *service {
	t.Helper()

	return testRoutingService(t, transport, []proxy.ClientRoute{{
		Name:   "hosted",
		Client: &routingProxyClient{url: "https://hosted.proxy", prometheus: []types.DatasourceInfo{{Type: "prometheus", Name: "metrics"}}},
	}})
}

func withoutStatus(t *testing.T, answer []byte) string {
	t.Helper()

	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(answer, &fields))
	delete(fields, "status")

	data, err := json.Marshal(fields)
	require.NoError(t, err)

	return string(data)
}

func TestPrometheusQueriesDecodeRecordedAnswers(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		recording, operation string
		args                 map[string]any
		check                func(t *testing.T, r operations.PrometheusQueryResult)
	}{
		{"prometheus_query_vector.json", "prometheus.query", map[string]any{"query": "up", "time": "1797540240"}, func(t *testing.T, r operations.PrometheusQueryResult) {
			require.Len(t, r.Data.Vector, 2)
			assert.Equal(t, map[string]string{"__name__": "up", "instance": "localhost:9090", "job": "prometheus"}, r.Data.Vector[0].Metric)
			assert.Equal(t, &operations.PrometheusPoint{Time: 1797540240, Value: "1"}, r.Data.Vector[0].Value)
			assert.Nil(t, r.Data.Vector[0].Histogram)

			histogram := r.Data.Vector[1].Histogram
			require.NotNil(t, histogram)
			assert.Nil(t, r.Data.Vector[1].Value)
			assert.Equal(t, "6", histogram.Histogram.Count)
			assert.Equal(t, "0.0021050269999999998", histogram.Histogram.Sum, "the sum keeps every digit Prometheus sent")
			require.Len(t, histogram.Histogram.Buckets, 6)
			assert.Equal(t, operations.PrometheusBucket{Lower: "0.0009765625", Upper: "0.0010649489576809157", Count: "1"}, histogram.Histogram.Buckets[5])
		}},
		{"prometheus_query_empty.json", "prometheus.query", map[string]any{"query": "no_such_metric"}, func(t *testing.T, r operations.PrometheusQueryResult) {
			assert.Equal(t, operations.PrometheusVector, r.Data.ResultType)
			assert.Empty(t, r.Data.Vector)
		}},
		{"prometheus_query_scalar.json", "prometheus.query", map[string]any{"query": "scalar(up) * 1.5"}, func(t *testing.T, r operations.PrometheusQueryResult) {
			assert.Equal(t, operations.PrometheusQueryData{ResultType: "scalar", Scalar: &operations.PrometheusPoint{Time: 1797540240, Value: "1.5"}}, r.Data)
		}},
		{"prometheus_query_string.json", "prometheus.query", map[string]any{"query": `"ethpandaops"`}, func(t *testing.T, r operations.PrometheusQueryResult) {
			assert.Equal(t, operations.PrometheusQueryData{ResultType: "string", String: &operations.PrometheusPoint{Time: 1797540240, Value: "ethpandaops"}}, r.Data)
		}},
		{"prometheus_query_annotations.json", "prometheus.query", map[string]any{"query": "quantile(2, rate(prometheus_build_info[1m]))"}, func(t *testing.T, r operations.PrometheusQueryResult) {
			require.Len(t, r.Data.Vector, 1)
			assert.Equal(t, "+Inf", r.Data.Vector[0].Value.Value)
			assert.Equal(t, []string{"PromQL warning: quantile value should be between 0 and 1, got 2 (1:10)"}, r.Warnings)
			require.Len(t, r.Infos, 1)
			assert.Contains(t, r.Infos[0], "metric might not be a counter")
		}},
		{"prometheus_query_range.json", "prometheus.query_range", map[string]any{"query": "up", "start": "1797540232", "end": "1797540240", "step": "4s"}, func(t *testing.T, r operations.PrometheusQueryResult) {
			require.Len(t, r.Data.Matrix, 2)
			assert.Equal(t, "prometheus_http_request_duration_seconds", r.Data.Matrix[0].Metric["__name__"])
			assert.Empty(t, r.Data.Matrix[0].Values)
			require.Len(t, r.Data.Matrix[0].Histograms, 3)
			assert.InDelta(t, 1797540232, r.Data.Matrix[0].Histograms[0].Time, 0)
			assert.Equal(t, "up", r.Data.Matrix[1].Metric["__name__"])
			assert.Equal(t, []operations.PrometheusPoint{{Time: 1797540232, Value: "1"}, {Time: 1797540236, Value: "1"}, {Time: 1797540240, Value: "1"}}, r.Data.Matrix[1].Values)
		}},
	} {
		t.Run(tc.recording, func(t *testing.T) {
			t.Parallel()

			answer := recorded(t, tc.recording)
			transport := &recordingTransport{body: string(answer), contentType: "application/json"}
			svc := prometheusService(t, transport)

			tc.args["datasource"] = "metrics"

			media, data, err := executeAsOperator(t, svc, tc.operation, tc.args)
			require.NoError(t, err)
			assert.Equal(t, "application/json", media.ContentType)
			assert.JSONEq(t, withoutStatus(t, answer), string(data), "the result is Prometheus's answer without its status")

			var result operations.PrometheusQueryResult
			require.NoError(t, json.Unmarshal(data, &result))
			tc.check(t, result)

			assert.Equal(t, "/prometheus/api/v1/"+strings.TrimPrefix(tc.operation, "prometheus."), transport.last.URL.Path)
			assert.Equal(t, tc.args["query"], transport.last.URL.Query().Get("query"))
			assert.Equal(t, "metrics", transport.last.Header.Get("X-Datasource"))
		})
	}
}

func TestPrometheusOperationsDecodeRecordedVictoriaMetricsAnswers(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		recording, operation string
		args                 map[string]any
	}{
		{"victoriametrics_query_vector.json", "prometheus.query", map[string]any{"query": `{__name__=~"up|vm_app_uptime_seconds"}`}},
		{"victoriametrics_query_range.json", "prometheus.query_range", map[string]any{"query": "up", "step": "10s"}},
		{"victoriametrics_labels.json", "prometheus.get_labels", map[string]any{}},
	} {
		answer := recorded(t, tc.recording)
		transport := &recordingTransport{body: string(answer), contentType: "application/json"}
		svc := prometheusService(t, transport)

		tc.args["datasource"] = "metrics"

		_, data, err := executeAsOperator(t, svc, tc.operation, tc.args)
		require.NoError(t, err, tc.recording)

		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(answer, &fields))
		assert.JSONEq(t, `{"data":`+string(fields["data"])+`}`, string(data), "%s: the data, without VictoriaMetrics' stats", tc.recording)
	}

	transport := &recordingTransport{status: http.StatusBadRequest, body: string(recorded(t, "victoriametrics_query_bad_data.json")), contentType: "application/json"}

	_, _, err := executeAsOperator(t, prometheusService(t, transport), operations.PrometheusQuery.ID, map[string]any{"datasource": "metrics", "query": "up["})
	assert.Equal(t, http.StatusBadRequest, resultStatus(operations.Media{}, err))
	assert.ErrorContains(t, err, `Prometheus: 400: error when executing query="up["`)
}

func TestPrometheusQueriesWarnWhenVictoriaMetricsAnswersPartially(t *testing.T) {
	t.Parallel()

	var answer map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(recorded(t, "victoriametrics_query_vector.json"), &answer))

	for partial, warned := range map[string]bool{"true": true, "false": false} {
		answer["isPartial"] = json.RawMessage(partial)
		body, err := json.Marshal(answer)
		require.NoError(t, err)

		transport := &recordingTransport{body: string(body), contentType: "application/json"}
		result := runAsOperator[operations.PrometheusQueryResult](t, prometheusService(t, transport), operations.PrometheusQuery.ID,
			map[string]any{"datasource": "metrics", "query": "up"})

		if warned {
			require.Len(t, result.Warnings, 1, "isPartial %s", partial)
			assert.Contains(t, result.Warnings[0], "partial")
		} else {
			assert.Empty(t, result.Warnings, "isPartial %s", partial)
		}
	}
}

func TestPrometheusQueryRangeSendsTheResolvedRange(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: string(recorded(t, "prometheus_query_range.json")), contentType: "application/json"}
	svc := prometheusService(t, transport)

	before := time.Now().Unix()
	_, _, err := executeAsOperator(t, svc, operations.PrometheusQueryRange.ID, map[string]any{"datasource": "metrics", "query": "up", "step": "5m"})
	require.NoError(t, err)

	sent := transport.last.URL.Query()
	start, err := strconv.ParseInt(sent.Get("start"), 10, 64)
	require.NoError(t, err)
	end, err := strconv.ParseInt(sent.Get("end"), 10, 64)
	require.NoError(t, err)

	assert.Equal(t, int64(3600), end-start, "start defaults to an hour before end")
	assert.GreaterOrEqual(t, end, before, "end defaults to now")
	assert.Equal(t, "300", sent.Get("step"))
}

func TestPrometheusLabelsDecodeRecordedAnswers(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		recording, operation, path string
		args                       map[string]any
		want                       []string
	}{
		{"prometheus_labels.json", "prometheus.get_labels", "/prometheus/api/v1/labels", map[string]any{"start": "1797540180", "end": "1797540240"}, []string{"__name__", "branch", "call"}},
		{"prometheus_label_values_job.json", "prometheus.get_label_values", "/prometheus/api/v1/label/job/values", map[string]any{"label": "job"}, []string{"prometheus"}},
	} {
		answer := recorded(t, tc.recording)
		transport := &recordingTransport{body: string(answer), contentType: "application/json"}
		svc := prometheusService(t, transport)

		tc.args["datasource"] = "metrics"

		_, data, err := executeAsOperator(t, svc, tc.operation, tc.args)
		require.NoError(t, err, tc.recording)
		assert.JSONEq(t, withoutStatus(t, answer), string(data), tc.recording)

		var labels operations.PrometheusLabels
		require.NoError(t, json.Unmarshal(data, &labels))
		assert.Equal(t, tc.want, labels.Data[:len(tc.want)], tc.recording)

		assert.Equal(t, tc.path, transport.last.URL.Path, tc.recording)

		for _, key := range []string{"start", "end"} {
			assert.Equal(t, tc.args[key] != nil, transport.last.URL.Query().Has(key), "%s: %s", tc.recording, key)
		}
	}
}

func TestPrometheusLabelValuesRefusesADotSegmentBeforeCallingPrometheus(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: string(recorded(t, "prometheus_label_values_job.json")), contentType: "application/json"}
	svc := prometheusService(t, transport)

	for _, label := range []string{".", ".."} {
		_, _, err := executeAsOperator(t, svc, operations.PrometheusGetLabelValues.ID, map[string]any{"datasource": "metrics", "label": label})
		assert.Equal(t, http.StatusBadRequest, resultStatus(operations.Media{}, err), label)
	}

	assert.Zero(t, transport.calls)

	_, _, err := executeAsOperator(t, svc, operations.PrometheusGetLabelValues.ID, map[string]any{"datasource": "metrics", "label": "__name__"})
	require.NoError(t, err)
	assert.Equal(t, 1, transport.calls)
}

func TestPrometheusErrorsKeepTheirStatusAndOtherAnswersAreRefused(t *testing.T) {
	t.Parallel()

	vector := string(recorded(t, "prometheus_query_vector.json"))

	for name, tc := range map[string]struct {
		status  int
		body    string
		want    int
		message string
	}{
		"bad data":                   {http.StatusBadRequest, string(recorded(t, "prometheus_query_bad_data.json")), http.StatusBadRequest, `Prometheus: bad_data: invalid parameter "query"`},
		"execution error":            {http.StatusUnprocessableEntity, string(recorded(t, "prometheus_query_execution_error.json")), http.StatusUnprocessableEntity, "Prometheus: execution: found duplicate series"},
		"error status with HTTP 200": {http.StatusOK, string(recorded(t, "prometheus_query_bad_data.json")), http.StatusBadGateway, "Prometheus: bad_data"},
		"not JSON":                   {http.StatusOK, "<html>login</html>", http.StatusBadGateway, "something other than its API's JSON"},
		"a proxy error":              {http.StatusServiceUnavailable, "upstream unavailable", http.StatusServiceUnavailable, "upstream unavailable"},
		"no data":                    {http.StatusOK, `{"status":"success"}`, http.StatusBadGateway, "has no data"},
		"no result":                  {http.StatusOK, `{"status":"success","data":{"resultType":"vector"}}`, http.StatusBadGateway, "no result"},
		"null result":                {http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":null}}`, http.StatusBadGateway, "null"},
		"unknown result type":        {http.StatusOK, strings.Replace(vector, `"vector"`, `"vectors"`, 1), http.StatusBadGateway, `unknown result type "vectors"`},
		"a sample without metric":    {http.StatusOK, strings.Replace(vector, `"metric"`, `"labels"`, 1), http.StatusBadGateway, "has no metric"},
		"a sample with no value":     {http.StatusOK, strings.Replace(vector, `"value"`, `"val"`, 1), http.StatusBadGateway, "exactly one of value and histogram"},
		"a numeric value":            {http.StatusOK, strings.Replace(vector, `"1"]`, `1]`, 1), http.StatusBadGateway, "item 1"},
		"a null timestamp":           {http.StatusOK, strings.Replace(vector, `[1797540240,"1"]`, `[null,"1"]`, 1), http.StatusBadGateway, "item 0"},
		"a null value":               {http.StatusOK, strings.Replace(vector, `[1797540240,"1"]`, `[1797540240,null]`, 1), http.StatusBadGateway, "item 1"},
		"a three-item point":         {http.StatusOK, strings.Replace(vector, `"1"]`, `"1",2]`, 1), http.StatusBadGateway, "has 3 items"},
		"a histogram without sum":    {http.StatusOK, strings.Replace(vector, `"sum"`, `"total"`, 1), http.StatusBadGateway, "has no sum"},
		"a bucket count as a number": {http.StatusOK, strings.Replace(vector, `"0.0010649489576809157","1"]`, `"0.0010649489576809157",1]`, 1), http.StatusBadGateway, "item 3"},
		"a series without points":    {http.StatusOK, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{}}]}}`, http.StatusBadGateway, "no values or histograms"},
		"scalar as a string":         {http.StatusOK, `{"status":"success","data":{"resultType":"scalar","result":"1.5"}}`, http.StatusBadGateway, "scalar result"},
	} {
		transport := &recordingTransport{status: tc.status, body: tc.body, contentType: "application/json"}
		svc := prometheusService(t, transport)

		_, _, err := executeAsOperator(t, svc, operations.PrometheusQuery.ID, map[string]any{"datasource": "metrics", "query": "up"})
		require.Error(t, err, name)
		assert.Equal(t, tc.want, resultStatus(operations.Media{}, err), name)
		assert.Contains(t, err.Error(), tc.message, name)
	}

	for name, body := range map[string]string{
		"labels that are not strings": `{"status":"success","data":["job",1]}`,
		"a null label":                `{"status":"success","data":["job",null]}`,
		"labels as an object":         `{"status":"success","data":{"job":"x"}}`,
	} {
		transport := &recordingTransport{body: body, contentType: "application/json"}
		svc := prometheusService(t, transport)

		_, _, err := executeAsOperator(t, svc, operations.PrometheusGetLabels.ID, map[string]any{"datasource": "metrics"})
		assert.Equal(t, http.StatusBadGateway, resultStatus(operations.Media{}, err), name)
	}
}
