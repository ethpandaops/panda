package operations

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

type PrometheusQueryArgs struct {
	Datasource string `json:"datasource" required:"true" description:"Datasource name from datasources.list"`
	Query      string `json:"query" required:"true" expression:"promql" description:"PromQL"`
	Time       string `json:"time,omitempty" description:"Evaluation time: RFC 3339, unix seconds, now, or now-<duration> such as now-1h; defaults to now"`
}

type PrometheusQueryRangeArgs struct {
	Datasource string `json:"datasource" required:"true" description:"Datasource name from datasources.list"`
	Query      string `json:"query" required:"true" expression:"promql" description:"PromQL"`
	Start      string `json:"start,omitempty" description:"Start: RFC 3339, unix seconds, now, or now-<duration> such as now-1h; defaults to now-1h"`
	End        string `json:"end,omitempty" description:"End: RFC 3339, unix seconds, now, or now-<duration>; defaults to now"`
	Step       string `json:"step" required:"true" pattern:"^[0-9]+[smhdw]$" description:"Resolution, e.g. 30s or 5m"`
}

type PrometheusGetLabelsArgs struct {
	Datasource string `json:"datasource" required:"true" description:"Datasource name from datasources.list"`
	Start      string `json:"start,omitempty" description:"Only labels of series seen after this time: RFC 3339, unix seconds, now, or now-<duration>"`
	End        string `json:"end,omitempty" description:"Only labels of series seen before this time: RFC 3339, unix seconds, now, or now-<duration>"`
}

type PrometheusGetLabelValuesArgs struct {
	Datasource string `json:"datasource" required:"true" description:"Datasource name from datasources.list"`
	Label      string `json:"label" required:"true" description:"Label name, such as job; __name__ lists metric names"`
	Start      string `json:"start,omitempty" description:"Only values of series seen after this time: RFC 3339, unix seconds, now, or now-<duration>"`
	End        string `json:"end,omitempty" description:"Only values of series seen before this time: RFC 3339, unix seconds, now, or now-<duration>"`
}

// PrometheusResponse is a successful answer of the Prometheus HTTP API without
// its status: the data, and the warnings and infos Prometheus annotated it with.
type PrometheusResponse[D any] struct {
	Data     D        `json:"data" required:"true"`
	Warnings []string `json:"warnings,omitempty"`
	Infos    []string `json:"infos,omitempty"`
}

type (
	PrometheusQueryResult = PrometheusResponse[PrometheusQueryData]
	PrometheusLabels      = PrometheusResponse[[]string]
)

// The result types of a PromQL query.
const (
	PrometheusVector = "vector"
	PrometheusMatrix = "matrix"
	PrometheusScalar = "scalar"
	PrometheusString = "string"
)

// PrometheusQueryData is the data of a query or query_range answer. ResultType
// says which of Vector, Matrix, Scalar and String holds the result; in JSON it
// is {"resultType": ..., "result": ...}, as Prometheus sends it.
type PrometheusQueryData struct {
	ResultType string             `json:"resultType" required:"true"`
	Vector     []PrometheusSample `json:"-"`
	Matrix     []PrometheusSeries `json:"-"`
	Scalar     *PrometheusPoint   `json:"-"`
	String     *PrometheusPoint   `json:"-"`
}

// PrometheusSample is one series of a vector with either a float Value or a
// native Histogram.
type PrometheusSample struct {
	Metric    map[string]string         `json:"metric" required:"true"`
	Value     *PrometheusPoint          `json:"value,omitempty"`
	Histogram *PrometheusHistogramPoint `json:"histogram,omitempty"`
}

// PrometheusSeries is one series of a matrix with its float Values, its native
// Histograms, or both.
type PrometheusSeries struct {
	Metric     map[string]string          `json:"metric" required:"true"`
	Values     []PrometheusPoint          `json:"values,omitempty"`
	Histograms []PrometheusHistogramPoint `json:"histograms,omitempty"`
}

// PrometheusPoint is a value at a time, [<unix seconds>, "<value>"] in JSON.
// Value stays the string Prometheus sent, so NaN, +Inf and every digit survive.
type PrometheusPoint struct {
	Time  float64
	Value string
}

// PrometheusHistogramPoint is a native histogram at a time,
// [<unix seconds>, {"count", "sum", "buckets"}] in JSON.
type PrometheusHistogramPoint struct {
	Time      float64
	Histogram PrometheusHistogram
}

type PrometheusHistogram struct {
	Count   string             `json:"count" required:"true"`
	Sum     string             `json:"sum" required:"true"`
	Buckets []PrometheusBucket `json:"buckets,omitempty"`
}

// PrometheusBucket is [<boundary rule>, "<lower>", "<upper>", "<count>"] in
// JSON. The boundary rule is 0 for (lower, upper], 1 for [lower, upper),
// 2 for (lower, upper) and 3 for [lower, upper].
type PrometheusBucket struct {
	Boundaries int
	Lower      string
	Upper      string
	Count      string
}

func (d PrometheusQueryData) MarshalJSON() ([]byte, error) {
	var result any

	switch d.ResultType {
	case PrometheusVector:
		result = d.Vector
	case PrometheusMatrix:
		result = d.Matrix
	case PrometheusScalar:
		result = d.Scalar
	case PrometheusString:
		result = d.String
	}

	return json.Marshal(struct {
		ResultType string `json:"resultType"`
		Result     any    `json:"result"`
	}{d.ResultType, result})
}

func (d *PrometheusQueryData) UnmarshalJSON(data []byte) error {
	var answer struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	}

	if err := json.Unmarshal(data, &answer); err != nil {
		return err
	}

	if answer.Result == nil {
		return errors.New("the query answer has no result")
	}

	decoded := PrometheusQueryData{ResultType: answer.ResultType}

	var err error

	switch answer.ResultType {
	case PrometheusVector:
		decoded.Vector, err = DecodeResult[[]PrometheusSample](answer.Result)
		for i := 0; err == nil && i < len(decoded.Vector); i++ {
			if (decoded.Vector[i].Value == nil) == (decoded.Vector[i].Histogram == nil) {
				err = fmt.Errorf("sample %d needs exactly one of value and histogram", i)
			}
		}
	case PrometheusMatrix:
		decoded.Matrix, err = DecodeResult[[]PrometheusSeries](answer.Result)
		for i := 0; err == nil && i < len(decoded.Matrix); i++ {
			if len(decoded.Matrix[i].Values) == 0 && len(decoded.Matrix[i].Histograms) == 0 {
				err = fmt.Errorf("series %d has no values or histograms", i)
			}
		}
	case PrometheusScalar, PrometheusString:
		var point PrometheusPoint

		point, err = DecodeResult[PrometheusPoint](answer.Result)
		if answer.ResultType == PrometheusScalar {
			decoded.Scalar = &point
		} else {
			decoded.String = &point
		}
	default:
		return fmt.Errorf("unknown result type %q", answer.ResultType)
	}

	if err != nil {
		return fmt.Errorf("%s result: %w", answer.ResultType, err)
	}

	*d = decoded

	return nil
}

func (p PrometheusPoint) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{p.Time, p.Value})
}

func (p *PrometheusPoint) UnmarshalJSON(data []byte) error {
	return decodeTuple(data, &p.Time, &p.Value)
}

func (p PrometheusHistogramPoint) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{p.Time, p.Histogram})
}

func (p *PrometheusHistogramPoint) UnmarshalJSON(data []byte) error {
	var histogram json.RawMessage

	if err := decodeTuple(data, &p.Time, &histogram); err != nil {
		return err
	}

	decoded, err := DecodeResult[PrometheusHistogram](histogram)
	if err != nil {
		return err
	}

	p.Histogram = decoded

	return nil
}

func (b PrometheusBucket) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{b.Boundaries, b.Lower, b.Upper, b.Count})
}

func (b *PrometheusBucket) UnmarshalJSON(data []byte) error {
	return decodeTuple(data, &b.Boundaries, &b.Lower, &b.Upper, &b.Count)
}

func decodeTuple(data []byte, into ...any) error {
	var items []json.RawMessage

	if err := json.Unmarshal(data, &items); err != nil {
		return err
	}

	if len(items) != len(into) {
		return fmt.Errorf("%s has %d items, want %d", data, len(items), len(into))
	}

	for i, item := range items {
		if bytes.Equal(bytes.TrimSpace(item), []byte("null")) {
			return fmt.Errorf("item %d of %s is null", i, data)
		}

		if err := json.Unmarshal(item, into[i]); err != nil {
			return fmt.Errorf("item %d of %s: %w", i, data, err)
		}
	}

	return nil
}
