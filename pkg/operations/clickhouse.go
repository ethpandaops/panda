package operations

type ClickHouseQueryArgs struct {
	Datasource string         `json:"datasource" required:"true" description:"Datasource name from datasources.list"`
	SQL        string         `json:"sql" required:"true" description:"SQL; filter by partition keys and add LIMIT"`
	Parameters map[string]any `json:"parameters,omitempty" flag:"param" description:"Query parameters, referenced as {name:Type} in the SQL"`
	Format     string         `json:"format,omitempty" pattern:"^[A-Za-z0-9]+$" description:"ClickHouse output format when the SQL has no FORMAT clause, e.g. JSON, JSONEachRow, CSVWithNames or Parquet; defaults to TabSeparatedWithNames"`
}
