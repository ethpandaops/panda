package operations

type BenchmarkoorDatasourceArgs struct {
	Datasource string `json:"datasource,omitempty" description:"Benchmarkoor datasource name from datasources.list; may be omitted when only one is available"`
}

type BenchmarkoorListRunsArgs struct {
	Datasource string            `json:"datasource,omitempty" description:"Benchmarkoor datasource name from datasources.list; may be omitted when only one is available"`
	Limit      uint64            `json:"limit,omitempty" description:"Maximum rows; the server defaults to 100, max 10000"`
	Offset     uint64            `json:"offset,omitempty" description:"Rows to skip"`
	Select     string            `json:"select,omitempty" description:"Comma-separated columns to return"`
	Order      string            `json:"order,omitempty" description:"Comma-separated sort directives, column.asc or column.desc, e.g. timestamp.desc"`
	Filters    map[string]string `json:"filters,omitempty" description:"Column filters as {column: \"operator.value\"}, PostgREST style, e.g. {\"tests_failed\": \"gt.0\"} or {\"client\": \"eq.geth\"}; columns are lowercase snake_case and cannot be limit, offset, select or order"`
	RunID      string            `json:"run_id,omitempty" description:"Only rows for this run id"`
	Client     string            `json:"client,omitempty" description:"Only rows for this execution client, e.g. geth, reth, nethermind, besu, erigon"`
	Status     string            `json:"status,omitempty" description:"Only runs with this status: running, completed, failed, container_died, cancelled or timeout"`
	SuiteHash  string            `json:"suite_hash,omitempty" description:"Only rows for this suite hash"`
}

type BenchmarkoorListSuitesArgs struct {
	Datasource string            `json:"datasource,omitempty" description:"Benchmarkoor datasource name from datasources.list; may be omitted when only one is available"`
	Limit      uint64            `json:"limit,omitempty" description:"Maximum rows; the server defaults to 100, max 10000"`
	Offset     uint64            `json:"offset,omitempty" description:"Rows to skip"`
	Select     string            `json:"select,omitempty" description:"Comma-separated columns to return"`
	Order      string            `json:"order,omitempty" description:"Comma-separated sort directives, column.asc or column.desc, e.g. indexed_at.desc"`
	Filters    map[string]string `json:"filters,omitempty" description:"Column filters as {column: \"operator.value\"}, PostgREST style, e.g. {\"name\": \"like.*osaka*\"}; columns are lowercase snake_case and cannot be limit, offset, select or order"`
	SuiteHash  string            `json:"suite_hash,omitempty" description:"Only rows for this suite hash"`
}

type BenchmarkoorTestStatsArgs struct {
	Datasource string            `json:"datasource,omitempty" description:"Benchmarkoor datasource name from datasources.list; may be omitted when only one is available"`
	Limit      uint64            `json:"limit,omitempty" description:"Maximum rows; the server defaults to 100, max 10000"`
	Offset     uint64            `json:"offset,omitempty" description:"Rows to skip"`
	Select     string            `json:"select,omitempty" description:"Comma-separated columns to return"`
	Order      string            `json:"order,omitempty" description:"Comma-separated sort directives, column.asc or column.desc, e.g. test_mgas_s.desc"`
	Filters    map[string]string `json:"filters,omitempty" description:"Column filters as {column: \"operator.value\"}, PostgREST style, e.g. {\"test_mgas_s\": \"lt.50\"}; columns are lowercase snake_case and cannot be limit, offset, select or order"`
	RunID      string            `json:"run_id,omitempty" description:"Only rows for this run id"`
	Client     string            `json:"client,omitempty" description:"Only rows for this execution client, e.g. geth, reth, nethermind, besu, erigon"`
	TestName   string            `json:"test_name,omitempty" description:"Only rows for this test name"`
	SuiteHash  string            `json:"suite_hash,omitempty" description:"Only rows for this suite hash"`
}

type BenchmarkoorRunArgs struct {
	Datasource string `json:"datasource,omitempty" description:"Benchmarkoor datasource name from datasources.list; may be omitted when only one is available"`
	RunID      string `json:"run_id" required:"true" description:"Run id from benchmarkoor.list_runs"`
}

type BenchmarkoorSuiteArgs struct {
	Datasource string `json:"datasource,omitempty" description:"Benchmarkoor datasource name from datasources.list; may be omitted when only one is available"`
	SuiteHash  string `json:"suite_hash" required:"true" description:"Suite hash from benchmarkoor.list_suites or a run's suite_hash"`
}

type BenchmarkoorSuiteStatsArgs struct {
	Datasource       string `json:"datasource,omitempty" description:"Benchmarkoor datasource name from datasources.list; may be omitted when only one is available"`
	SuiteHash        string `json:"suite_hash" required:"true" description:"Suite hash from benchmarkoor.list_suites or a run's suite_hash"`
	MaxRunsPerClient uint64 `json:"max_runs_per_client,omitempty" description:"Only each client's most recent N runs, 1 to 200; benchmarkoor defaults to 30"`
}

type BenchmarkoorFileArgs struct {
	Datasource string `json:"datasource,omitempty" description:"Benchmarkoor datasource name from datasources.list; may be omitted when only one is available"`
	Path       string `json:"path" required:"true" description:"Storage path relative to a discovery path, e.g. <discovery_path>/runs/<run_id>/result.json; must not contain .."`
}

// BenchmarkoorLink is a benchmarkoor UI URL and the datasource whose UI it
// points into.
type BenchmarkoorLink struct {
	URL        string `json:"url"`
	Datasource string `json:"datasource"`
}
