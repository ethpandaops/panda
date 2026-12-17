package operations

// ClickHouseDefaultFormat is the format clickhouse.query answers in when the
// SQL names none: tab-separated rows under a header line.
const ClickHouseDefaultFormat = "TabSeparatedWithNames"

// ClickHouseFormatHeader carries the format ClickHouse answered in, which a
// FORMAT clause in the SQL decides.
const ClickHouseFormatHeader = "X-ClickHouse-Format"

type ClickHouseQueryArgs struct {
	Datasource string         `json:"datasource" required:"true" description:"Datasource name from datasources.list"`
	SQL        string         `json:"sql" required:"true" passthrough:"sql" description:"SQL; filter by partition keys and add LIMIT"`
	Parameters map[string]any `json:"parameters,omitempty" description:"Query parameters, referenced as {name:Type} in the SQL"`
}
