package operations

import "encoding/json"

type BenchmarkoorDatasourceArgs struct {
	Datasource string `json:"datasource,omitempty" description:"Benchmarkoor datasource name from datasources.list; may be omitted when only one is available"`
}

type BenchmarkoorListRunsArgs struct {
	Datasource string            `json:"datasource,omitempty" description:"Benchmarkoor datasource name from datasources.list; may be omitted when only one is available"`
	Limit      uint64            `json:"limit,omitempty" description:"Maximum rows; the server defaults to 100, max 10000"`
	Offset     uint64            `json:"offset,omitempty" description:"Rows to skip"`
	Select     string            `json:"select,omitempty" passthrough:"postgrest" description:"Comma-separated columns to return"`
	Order      string            `json:"order,omitempty" description:"Comma-separated sort directives, column.asc or column.desc, e.g. timestamp.desc"`
	Filters    map[string]string `json:"filters,omitempty" passthrough:"postgrest" description:"Column filters as {column: \"operator.value\"}, PostgREST style, e.g. {\"tests_failed\": \"gt.0\"} or {\"client\": \"eq.geth\"}; columns are lowercase snake_case and cannot be limit, offset, select or order"`
	RunID      string            `json:"run_id,omitempty" description:"Only rows for this run id"`
	Client     string            `json:"client,omitempty" description:"Only rows for this execution client, e.g. geth, reth, nethermind, besu, erigon"`
	Status     string            `json:"status,omitempty" description:"Only runs with this status: running, completed, failed, container_died, cancelled or timeout"`
	SuiteHash  string            `json:"suite_hash,omitempty" description:"Only rows for this suite hash"`
}

type BenchmarkoorListSuitesArgs struct {
	Datasource string            `json:"datasource,omitempty" description:"Benchmarkoor datasource name from datasources.list; may be omitted when only one is available"`
	Limit      uint64            `json:"limit,omitempty" description:"Maximum rows; the server defaults to 100, max 10000"`
	Offset     uint64            `json:"offset,omitempty" description:"Rows to skip"`
	Select     string            `json:"select,omitempty" passthrough:"postgrest" description:"Comma-separated columns to return"`
	Order      string            `json:"order,omitempty" description:"Comma-separated sort directives, column.asc or column.desc, e.g. indexed_at.desc"`
	Filters    map[string]string `json:"filters,omitempty" passthrough:"postgrest" description:"Column filters as {column: \"operator.value\"}, PostgREST style, e.g. {\"name\": \"like.*osaka*\"}; columns are lowercase snake_case and cannot be limit, offset, select or order"`
	SuiteHash  string            `json:"suite_hash,omitempty" description:"Only rows for this suite hash"`
}

type BenchmarkoorTestStatsArgs struct {
	Datasource string            `json:"datasource,omitempty" description:"Benchmarkoor datasource name from datasources.list; may be omitted when only one is available"`
	Limit      uint64            `json:"limit,omitempty" description:"Maximum rows; the server defaults to 100, max 10000"`
	Offset     uint64            `json:"offset,omitempty" description:"Rows to skip"`
	Select     string            `json:"select,omitempty" passthrough:"postgrest" description:"Comma-separated columns to return"`
	Order      string            `json:"order,omitempty" description:"Comma-separated sort directives, column.asc or column.desc, e.g. test_mgas_s.desc"`
	Filters    map[string]string `json:"filters,omitempty" passthrough:"postgrest" description:"Column filters as {column: \"operator.value\"}, PostgREST style, e.g. {\"test_mgas_s\": \"lt.50\"}; columns are lowercase snake_case and cannot be limit, offset, select or order"`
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
	Path       string `json:"path" required:"true" passthrough:"path" description:"Storage path relative to a discovery path, e.g. <discovery_path>/runs/<run_id>/result.json; must not contain .."`
}

// BenchmarkoorIndex is every indexed benchmark run, newest first, as
// benchmarkoor's /index reports it. Generated is when benchmarkoor built it,
// in unix seconds.
type BenchmarkoorIndex struct {
	Generated int64                    `json:"generated" required:"true"`
	Entries   []BenchmarkoorIndexEntry `json:"entries" required:"true"`
}

type BenchmarkoorIndexEntry struct {
	DiscoveryPath       string                `json:"discovery_path" required:"true"`
	RunID               string                `json:"run_id" required:"true"`
	Timestamp           int64                 `json:"timestamp" required:"true"`
	TimestampEnd        int64                 `json:"timestamp_end,omitempty"`
	SuiteHash           string                `json:"suite_hash,omitempty"`
	Instance            *BenchmarkoorInstance `json:"instance" required:"true"`
	Tests               BenchmarkoorTests     `json:"tests" required:"true"`
	Status              string                `json:"status,omitempty"`
	TerminationReason   string                `json:"termination_reason,omitempty"`
	Metadata            map[string]string     `json:"metadata,omitempty"`
	DeletionRequestedAt int64                 `json:"deletion_requested_at,omitempty"`
	DeletionError       string                `json:"deletion_error,omitempty"`
}

type BenchmarkoorInstance struct {
	ID               string `json:"id" required:"true"`
	Client           string `json:"client" required:"true"`
	Image            string `json:"image" required:"true"`
	RollbackStrategy string `json:"rollback_strategy,omitempty"`
}

type BenchmarkoorTests struct {
	Total  int                `json:"tests_total" required:"true"`
	Passed int                `json:"tests_passed" required:"true"`
	Failed int                `json:"tests_failed" required:"true"`
	Steps  *BenchmarkoorSteps `json:"steps" required:"true"`
}

// BenchmarkoorSteps sums a run's setup, test and cleanup steps over its
// tests. Durations are nanoseconds; GasUsedDuration is the time of the steps
// that reported gas.
type BenchmarkoorSteps struct {
	Setup   *BenchmarkoorStep `json:"setup,omitempty"`
	Test    *BenchmarkoorStep `json:"test,omitempty"`
	Cleanup *BenchmarkoorStep `json:"cleanup,omitempty"`
}

type BenchmarkoorStep struct {
	Success         int                         `json:"success" required:"true"`
	Fail            int                         `json:"fail" required:"true"`
	Duration        int64                       `json:"duration" required:"true"`
	GasUsed         uint64                      `json:"gas_used" required:"true"`
	GasUsedDuration int64                       `json:"gas_used_duration" required:"true"`
	ResourceTotals  *BenchmarkoorResourceTotals `json:"resource_totals,omitempty"`
}

type BenchmarkoorResourceTotals struct {
	CPUUsec          uint64 `json:"cpu_usec" required:"true"`
	MemoryDeltaBytes int64  `json:"memory_delta_bytes" required:"true"`
	MemoryBytes      uint64 `json:"memory_bytes,omitempty"`
	DiskReadBytes    uint64 `json:"disk_read_bytes" required:"true"`
	DiskWriteBytes   uint64 `json:"disk_write_bytes" required:"true"`
	DiskReadIOPS     uint64 `json:"disk_read_iops" required:"true"`
	DiskWriteIOPS    uint64 `json:"disk_write_iops" required:"true"`
}

// BenchmarkoorRun is one row of benchmarkoor's runs table. IndexedAt,
// ReindexedAt and DeletionRequestedAt are RFC 3339 times.
type BenchmarkoorRun struct {
	ID                  uint64             `json:"id" required:"true"`
	DiscoveryPath       string             `json:"discovery_path" required:"true"`
	RunID               string             `json:"run_id" required:"true"`
	Timestamp           int64              `json:"timestamp" required:"true"`
	TimestampEnd        int64              `json:"timestamp_end" required:"true"`
	SuiteHash           string             `json:"suite_hash" required:"true"`
	Status              string             `json:"status" required:"true"`
	TerminationReason   string             `json:"termination_reason" required:"true"`
	HasResult           bool               `json:"has_result" required:"true"`
	InstanceID          string             `json:"instance_id" required:"true"`
	Client              string             `json:"client" required:"true"`
	Image               string             `json:"image" required:"true"`
	RollbackStrategy    string             `json:"rollback_strategy" required:"true"`
	TestsTotal          int                `json:"tests_total" required:"true"`
	TestsPassed         int                `json:"tests_passed" required:"true"`
	TestsFailed         int                `json:"tests_failed" required:"true"`
	Steps               *BenchmarkoorSteps `json:"steps_json,omitempty"`
	IndexedAt           string             `json:"indexed_at" required:"true"`
	ReindexedAt         *string            `json:"reindexed_at,omitempty"`
	DeletionRequestedAt *string            `json:"deletion_requested_at,omitempty"`
	DeletionError       string             `json:"deletion_error,omitempty"`
}

// BenchmarkoorSuiteStats maps each test of a suite to its recent runs, slowest
// first.
type BenchmarkoorSuiteStats map[string]BenchmarkoorTestDurations

type BenchmarkoorTestDurations struct {
	Durations []BenchmarkoorRunDuration `json:"durations" required:"true"`
}

// BenchmarkoorRunDuration is one run of a test. Times are nanoseconds;
// RejectedTimeNs is the time the client took to reject the test's
// expected-invalid payloads.
type BenchmarkoorRunDuration struct {
	RunID          string                        `json:"id" required:"true"`
	Client         string                        `json:"client" required:"true"`
	GasUsed        uint64                        `json:"gas_used" required:"true"`
	TimeNs         int64                         `json:"time_ns" required:"true"`
	RejectedTimeNs int64                         `json:"rejected_time_ns,omitempty"`
	RunStart       int64                         `json:"run_start" required:"true"`
	RunEnd         int64                         `json:"run_end,omitempty"`
	Steps          *BenchmarkoorRunDurationSteps `json:"steps,omitempty"`
}

type BenchmarkoorRunDurationSteps struct {
	Setup   *BenchmarkoorRunDurationStep `json:"setup,omitempty"`
	Test    *BenchmarkoorRunDurationStep `json:"test,omitempty"`
	Cleanup *BenchmarkoorRunDurationStep `json:"cleanup,omitempty"`
}

type BenchmarkoorRunDurationStep struct {
	GasUsed        uint64                      `json:"gas_used" required:"true"`
	TimeNs         int64                       `json:"time_ns" required:"true"`
	RejectedTimeNs int64                       `json:"rejected_time_ns,omitempty"`
	RPCCallsCount  int                         `json:"rpc_calls_count,omitempty"`
	ResourceTotals *BenchmarkoorResourceTotals `json:"resource_totals,omitempty"`
}

// BenchmarkoorLiveRun is a benchmark run executing now, as its runner last
// reported it. Config is the run's config.json at that report, which
// benchmarkoor passes on without reading it.
type BenchmarkoorLiveRun struct {
	ID                     uint64                               `json:"id" required:"true"`
	DiscoveryPath          string                               `json:"discovery_path" required:"true"`
	RunID                  string                               `json:"run_id" required:"true"`
	Timestamp              int64                                `json:"timestamp" required:"true"`
	TimestampEnd           int64                                `json:"timestamp_end,omitempty"`
	SuiteHash              string                               `json:"suite_hash,omitempty"`
	Status                 string                               `json:"status" required:"true"`
	TerminationReason      string                               `json:"termination_reason,omitempty"`
	InstanceID             string                               `json:"instance_id,omitempty"`
	Client                 string                               `json:"client,omitempty"`
	Image                  string                               `json:"image,omitempty"`
	RollbackStrategy       string                               `json:"rollback_strategy,omitempty"`
	TestsTotal             int                                  `json:"tests_total" required:"true"`
	TestsPassed            int                                  `json:"tests_passed" required:"true"`
	TestsFailed            int                                  `json:"tests_failed" required:"true"`
	Metadata               map[string]string                    `json:"metadata,omitempty"`
	TotalGasUsed           int64                                `json:"total_gas_used,omitempty"`
	TotalGasUsedDurationNs int64                                `json:"total_gas_used_duration_ns,omitempty"`
	Tests                  map[string]BenchmarkoorLiveTestStats `json:"tests,omitempty"`
	Config                 json.RawMessage                      `json:"config,omitempty"`
	LastReportedAt         string                               `json:"last_reported_at" required:"true"`
}

type BenchmarkoorLiveTestStats struct {
	Passed             bool  `json:"passed"`
	GasUsed            int64 `json:"gas_used,omitempty"`
	GasUsedDurationNs  int64 `json:"gas_used_duration_ns,omitempty"`
	RejectedDurationNs int64 `json:"rejected_duration_ns,omitempty"`
}

// BenchmarkoorLink is a benchmarkoor UI URL and the datasource whose UI it
// points into.
type BenchmarkoorLink struct {
	URL        string `json:"url"`
	Datasource string `json:"datasource"`
}
