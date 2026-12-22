package operations

type PrometheusQueryArgs struct {
	Datasource string `json:"datasource" required:"true" description:"Datasource name from datasources.list"`
	Query      string `json:"query" required:"true" description:"PromQL"`
	Time       string `json:"time,omitempty" description:"Evaluation time: RFC 3339, unix seconds, now, or now-<duration> such as now-1h; defaults to now"`
}

type PrometheusQueryRangeArgs struct {
	Datasource string `json:"datasource" required:"true" description:"Datasource name from datasources.list"`
	Query      string `json:"query" required:"true" description:"PromQL"`
	Start      string `json:"start,omitempty" description:"Start: RFC 3339, unix seconds, now, or now-<duration> such as now-1h; defaults to now-1h"`
	End        string `json:"end,omitempty" description:"End: RFC 3339, unix seconds, now, or now-<duration>; defaults to now"`
	Step       string `json:"step" required:"true" flag:"step" pattern:"^[0-9]+[smhdw]$" description:"Resolution, e.g. 30s or 5m"`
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
