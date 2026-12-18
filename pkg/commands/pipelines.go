package commands

import (
	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/operations"
)

const cbtLong = `Query CBT, the transformation pipeline that builds the pre-aggregated
analytics tables (fct_*, int_*, dim_*). Model IDs are database.table.

Incremental transformations track processed (position, interval) ranges; the
position unit depends on the model's interval type (unix seconds for
slot-type models, block number for block-type models — see 'panda cbt
intervals').

Examples:
  panda cbt networks
  panda cbt models mainnet --search fct_block
  panda cbt bounds mainnet
  panda cbt bounds mainnet default.canonical_beacon_block
  panda cbt transformations mainnet --type incremental
  panda cbt transformation mainnet mainnet.fct_block
  panda cbt coverage mainnet mainnet.fct_block
  panda cbt coverage mainnet mainnet.fct_block --at 1749600000
  panda cbt runs mainnet
  panda cbt link mainnet mainnet.fct_block`

func cbtSpan(from, to string) string {
	return `{{if and (ge ` + from + ` 1260000000) (le ` + from + ` 4000000000) (ge ` + to + ` 1260000000) (le ` + to + ` 4000000000)}}  ({{unix ` +
		from + `}} → {{unix ` + to + `}}){{end}}`
}

func cbtModels(title, empty string) string {
	return `{{if not .models}}` + empty + `
{{else}}` + title + ` ({{.total}} total):
{{range .models}}  {{.id}}  ({{.type}})
{{end}}{{end}}`
}

func cbtCommands() map[string][]*spec {
	networks := listNames(operations.CBTListNetworks.ID, "networks")
	on := func(s *spec) *spec { return s.complete("network", networks) }

	return map[string][]*spec{
		operations.CBTListNetworks.ID: {serviceNetworks("cbt networks", "List networks with CBT instances", "No networks with CBT instances found.", "NETWORK")},
		operations.CBTListModels.ID: {
			on(run("cbt models", "List data models (external sources and transformations)").args("network").
				flag("type", "type", "Filter by model type (external, transformation)").
				flag("database", "database", "Filter by database").
				flag("search", "search", "Search models by name").
				template(cbtModels("Models", "No models found."))),
		},
		operations.CBTListExternalModels.ID: {
			on(run("cbt external", "List external source models, or get one by ID (detail is always JSON)").args("network").
				flag("database", "database", "Filter the listing by database").
				template(`{{if not .models}}No external models found.
{{else}}External models ({{.total}} total):
{{range .models}}  {{.id}}
{{end}}{{end}}`)),
		},
		operations.CBTGetExternalModel.ID: {
			on(run("cbt external", "List external source models, or get one by ID (detail is always JSON)").args("network", "id").when("id").json()),
		},
		operations.CBTGetExternalBounds.ID: {
			on(run("cbt bounds", "Show min/max available positions for external source models").args("network", "id?").
				hint(`{{if .args.id}}'bounds' covers external source models; for transformations (fct_*/int_*/dim_*) use 'panda cbt coverage {{.args.network}} {{.args.id}}'{{end}}`).
				template(`{{if not .bounds}}No external bounds found.
{{else}}{{range .bounds}}  {{.id}}  {{.min}}..{{.max}}` + cbtSpan(".min", ".max") + `  last_scan={{with .last_incremental_scan}}{{utc .}}{{else}}-{{end}}
{{end}}{{end}}`)),
		},
		operations.CBTListTransformations.ID: {
			on(run("cbt transformations", "List transformations").args("network").
				flag("type", "type", "Filter by type (scheduled, incremental)").
				flag("database", "database", "Filter by database").
				flag("status", "status", "Filter by status (success, failed, running, pending)").
				template(cbtModels("Transformations", "No transformations found."))),
		},
		operations.CBTGetTransformation.ID: {
			on(run("cbt transformation", "Get a transformation's definition: SQL, schedules, dependencies (always JSON)").args("network", "id").json()),
		},
		operations.CBTGetTransformationCoverage.ID: {
			on(run("cbt coverage", "Show processed (position, interval) ranges for transformations").args("network", "id?").
				hint(`{{if .args.id}}'coverage' covers transformations; for external source tables use 'panda cbt bounds {{.args.network}} {{.args.id}}'{{end}}`).
				template(`{{if not .coverage}}No coverage found.
{{else}}{{range .coverage}}  {{.id}}
{{if gt (len .ranges) 1}}    ({{len .ranges}} ranges — gaps between them are unprocessed)
{{end}}{{range .ranges}}{{$end := add .position .interval}}    position={{.position}} interval={{.interval}}` + cbtSpan(".position", "$end") + `
{{end}}{{end}}{{end}}`)),
		},
		operations.CBTDebugCoverage.ID: {
			on(run("cbt coverage", "Show processed (position, interval) ranges for transformations").args("network", "id").
				flag("at", "position", "Debug a specific position: explain coverage, dependency bounds, and blocking gaps (requires a model ID)").
				when("at").json()),
		},
		operations.CBTGetScheduledRuns.ID: {
			on(run("cbt runs", "Show last-run times for scheduled transformations").args("network", "id?").
				template(`{{if not .runs}}No scheduled runs found.
{{else}}{{range .runs}}  {{.id}}  last_run={{with .last_run}}{{utc .}}{{else}}-{{end}}
{{end}}{{end}}`)),
		},
		operations.CBTGetIntervalTypes.ID: {
			on(run("cbt intervals", "Show interval type definitions mapping positions to human units (always JSON)").args("network").json()),
		},
		operations.CBTLinkModel.ID: {on(run("cbt link", "Print a deep link to a model in the CBT web UI").args("network", "id").template(linkTemplate))},
	}
}

const benchmarkoorLong = `Query benchmarkoor, the execution-client benchmarking service. Runs replay
standardized test fixtures against EL clients (geth, reth, nethermind, besu,
erigon, ...) and record gas throughput (MGas/s), per-test wall time, system
resources, and per-block EL timing internals.

Runs of the same test set share a suite hash; use 'suite-stats' to compare
clients on identical workloads. Query commands accept PostgREST-style
--filter flags (column=operator.value) and --order (column.asc|desc).

The --datasource flag can be omitted when a single benchmarkoor datasource is
configured.

Examples:
  panda benchmarkoor datasources
  panda benchmarkoor index
  panda benchmarkoor runs --client geth --limit 10
  panda benchmarkoor runs --filter tests_failed=gt.0
  panda benchmarkoor run <run_id>
  panda benchmarkoor suites
  panda benchmarkoor suite-stats <suite_hash>
  panda benchmarkoor tests --run <run_id> --order test_mgas_s.desc
  panda benchmarkoor block-logs --run <run_id> --order timing_total_ms.desc
  panda benchmarkoor live
  panda benchmarkoor file <discovery_path>/runs/<run_id>/result.json
  panda benchmarkoor link <run_id>`

func benchmarkoorQuery(path, short, empty, line string) *spec {
	return run("benchmarkoor "+path, short).
		pairs("filter", "filters", "PostgREST filter, column=operator.value (e.g. tests_failed=gt.0); repeatable").
		flag("order", "order", "Sort directives (e.g. timestamp.desc)").
		flag("limit", "limit", "Maximum rows to return").
		flag("offset", "offset", "Rows to skip").
		template(`{{if not .data}}` + empty + `
{{else}}{{range .data}}` + line + `
{{end}}{{end}}`)
}

func benchmarkoorStats(path, short, empty, line string) *spec {
	return benchmarkoorQuery(path, short, empty, line).
		flag("run", "run_id", "Filter by run ID").
		flag("client", "client", "Filter by execution client").
		flag("test", "test_name", "Filter by test name").
		flag("select", "select", "Comma-separated columns to return")
}

func benchmarkoorCommands() map[string][]*spec {
	link := "{{.url}}\n"

	return map[string][]*spec{
		operations.BenchmarkoorGetIndex.ID: {
			run("benchmarkoor index", "List every indexed benchmark run across discovery paths, newest first").
				template(`{{if not .entries}}No benchmark runs indexed.
{{else}}{{range .entries}}{{$client := "-"}}{{with .instance}}{{$client = .client}}{{end}}  {{.run_id}}  {{unix .timestamp}}  {{printf "%-12s" $client}} {{printf "%-10s" .status}} passed={{.tests.tests_passed}}/{{.tests.tests_total}}  {{.discovery_path}}
{{end}}{{end}}`),
		},
		operations.BenchmarkoorListRuns.ID: {
			benchmarkoorQuery("runs", "List indexed benchmark runs", "No benchmark runs found.",
				`  {{.run_id}}  {{unix .timestamp}}  {{printf "%-12v" .client}} {{printf "%-10v" .status}} passed={{.tests_passed}}/{{.tests_total}}`).
				flag("client", "client", "Filter by execution client").
				flag("status", "status", "Filter by status (running, completed, failed, container_died, cancelled, timeout)").
				flag("suite", "suite_hash", "Filter by suite hash"),
		},
		operations.BenchmarkoorGetRun.ID: {run("benchmarkoor run", "Get one benchmark run with per-step stats (always JSON)").args("run_id").json()},
		operations.BenchmarkoorListSuites.ID: {
			benchmarkoorQuery("suites", "List indexed test suites", "No suites found.", `  {{.suite_hash}}  {{.name}}  tests={{.tests_total}}`),
		},
		operations.BenchmarkoorGetSuiteStats.ID: {
			run("benchmarkoor suite-stats", "Per-test duration/gas history for a suite across clients (always JSON)").args("suite_hash").
				flag("max-runs-per-client", "max_runs_per_client", "Cap recent runs per client included in the stats (1-200; benchmarkoor defaults to 30)").json(),
		},
		operations.BenchmarkoorQueryTestStats.ID: {
			benchmarkoorStats("tests", "Query per-test stats: gas used, wall time, MGas/s, resources", "No test stats found.",
				`  {{.test_name}}  {{printf "%-12v" .client}} {{.run_id}}  {{.test_mgas_s}} MGas/s`).
				flag("suite", "suite_hash", "Filter by suite hash"),
		},
		operations.BenchmarkoorQueryBlockLogs.ID: {
			benchmarkoorStats("block-logs", "Query per-block EL timing: execution/state/commit ms, throughput", "No block logs found.",
				`  block={{.block_number}}  {{printf "%-12v" .client}} total={{.timing_total_ms}}ms exec={{.timing_execution_ms}}ms  {{.throughput_mgas_per_sec}} MGas/s`),
		},
		operations.BenchmarkoorListLiveRuns.ID: {
			run("benchmarkoor live", "List currently-running benchmark runs").template(`{{if not .}}No benchmark runs currently executing.
{{else}}{{range .}}  {{.run_id}}  {{printf "%-12s" .client}} {{.tests_passed}}/{{.tests_total}} passed  last_report={{.last_reported_at}}
{{end}}{{end}}`),
		},
		operations.BenchmarkoorGetFile.ID: {
			run("benchmarkoor file", "Fetch a stored result file (e.g. <discovery_path>/runs/<run_id>/result.json)").args("path").media(),
		},
		operations.BenchmarkoorLinkRun.ID: {
			run("benchmarkoor link", "Print a deep link to a run (or, with --suite, a suite) in the web UI").args("run_id").template(link),
		},
		operations.BenchmarkoorLinkSuite.ID: {
			run("benchmarkoor link", "Print a deep link to a run (or, with --suite, a suite) in the web UI").args("suite_hash").
				selectedBy("suite", "Treat the ID as a suite hash and link to the suite page").template(link),
		},
	}
}

const clickhouseLong = `Execute SQL queries against ClickHouse datasources.

Datasource names come from 'panda datasources'; query syntax rules for a
dataset come from 'panda datasets <name>'. Use 'panda search examples "<topic>"'
for query patterns and 'panda schema' for table names, columns, and keys.

Examples:
  panda clickhouse list-datasources
  panda clickhouse query-raw <datasource> "SHOW DATABASES"
  panda clickhouse <datasource> "SELECT 1"`

var clickhouseTabular = &catalog.Tabular{
	FormatHeader: operations.ClickHouseFormatHeader,
	Formats:      []string{operations.ClickHouseDefaultFormat},
}

const clickhouseUnknownTable = `{{$m := lower .error.message}}` +
	`{{if or (contains $m "unknown table") (contains $m "unknown_table") (contains $m "unknown database") (contains $m "unknown_database")}}` +
	`ClickHouse could not find that table. List real tables with 'panda schema {{.args.datasource}}'.{{end}}`

func clickhouseQuery(path, short string) *spec {
	return run(path, short).args("datasource", "sql").
		pairs("param", "parameters", "Query parameter name=value, referenced as {name:Type} in the SQL; repeatable").
		complete("datasource", datasourceNames("clickhouse")).
		hint(clickhouseUnknownTable)
}

func clickhouseCommands() map[string][]*spec {
	query := clickhouseQuery("clickhouse query", "Execute a SQL query").long(`
Execute a SQL query against a ClickHouse datasource and print the rows
in the format ClickHouse answers in: tab-separated with a header line, unless
the SQL names another FORMAT. With --json the rows are printed as JSON columns
and rows, as query-raw prints them.

Datasource names come from 'panda datasources' or 'panda clickhouse list-datasources'.
Read 'panda datasets <name>' for a dataset's query syntax rules, use
'panda search examples "<topic>"' for query patterns, and
'panda schema <cluster> <database> <table>' to inspect a table before querying it.

Examples:
  panda clickhouse query <datasource> "SHOW DATABASES"
  panda clickhouse query <datasource> "SELECT 1 FORMAT JSONEachRow"
  panda clickhouse query-raw <datasource> "SELECT 1"`)
	query.cmd.Render = catalog.Render{Kind: catalog.RenderMedia, Tabular: clickhouseTabular}

	shorthand := clickhouseQuery("clickhouse", "Query ClickHouse databases")
	shorthand.cmd.Render = query.cmd.Render

	raw := clickhouseQuery("clickhouse query-raw", "Execute a SQL query and print its rows as JSON columns and rows").long(`
Execute a SQL query and print the rows as JSON: {"columns": [...], "rows": [[...]]}.
When the SQL names another FORMAT, the rows are printed as ClickHouse answered;
with --json only a JSON format is printed, and any other is an error.

Keep result sets bounded: aggregate in SQL or add a LIMIT when inspecting rows.
For cross-source analysis, run separate bounded queries and combine them in a
client-side step instead of dumping unbounded rows through shell JSON.`)
	raw.cmd.Render = catalog.Render{Kind: catalog.RenderRows, Tabular: clickhouseTabular}

	return map[string][]*spec{operations.ClickHouseQuery.ID: {shorthand, query, raw}}
}

const prometheusLong = `Query Prometheus for infrastructure metrics.

Prometheus datasource names are deployment-specific. List them before querying.
If you do not know the metric name, discover names through the __name__ label
with --contains and --limit so the output stays small.

Examples:
  panda prometheus list-datasources
  panda prometheus label-values <datasource> __name__ --contains '<term>' --limit 50
  panda prometheus labels <datasource>
  panda prometheus label-values <datasource> job --contains '<term>' --limit 50
  panda prometheus query <datasource> "up"
  panda prometheus query-range <datasource> "rate(http_requests_total[5m])" --start now-1h --end now --step 1m`

const (
	promNotes     = "{{range .warnings}}warning: {{.}}\n{{end}}{{range .infos}}info: {{.}}\n{{end}}"
	promHistogram = `histogram count={{.count}} sum={{.sum}} buckets={{if .buckets}}{{len .buckets}}{{else}}0{{end}}`
	promResult    = `{{$type := .data.resultType}}{{if eq $type "vector"}}{{range .data.result}}{{labels .metric}} => {{if .value}}{{index .value 1}}{{else}}{{with index .histogram 1}}` + promHistogram + `{{end}}{{end}}
{{end}}{{else if eq $type "matrix"}}{{range .data.result}}{{labels .metric}}:
{{range .values}}  {{unix (index . 0)}} => {{index . 1}}
{{end}}{{range .histograms}}  {{unix (index . 0)}} => {{with index . 1}}` + promHistogram + `{{end}}
{{end}}{{end}}{{else}}{{index .data.result 1}}
{{end}}`
	promValues = `{{range limit (filter .data (option "contains")) (option "limit")}}{{.}}
{{end}}`
	timeUsage = "(RFC3339, unix, or 'now-1h')"
)

func prometheusCommands() map[string][]*spec {
	ds := datasourceNames("prometheus")

	return map[string][]*spec{
		operations.PrometheusQuery.ID: {
			run("prometheus query", "Execute an instant PromQL query").args("datasource", "query").long(`
Execute an instant PromQL query.

Datasource names come from 'panda prometheus list-datasources'. Metric names
and labels are deployment-specific; discover metric names with:
  panda prometheus label-values <datasource> __name__ --contains '<term>' --limit 50`).
				flag("time", "time", "Evaluation timestamp "+timeUsage).complete("datasource", ds).template(promResult).notes(promNotes),
		},
		operations.PrometheusQueryRange.ID: {
			run("prometheus query-range", "Execute a range PromQL query").args("datasource", "query").
				flag("start", "start", "Start time (RFC3339, unix, or 'now-1h'; default 'now-1h')").
				flag("end", "end", "End time (RFC3339, unix, or 'now'; default 'now')").
				flag("step", "step", "Resolution step e.g. '1m' (required)").
				complete("datasource", ds).template(promResult).notes(promNotes),
		},
		operations.PrometheusGetLabels.ID: {
			run("prometheus labels", "List all label names").args("datasource").long(`
List all label names for a Prometheus datasource.

Datasource names come from 'panda prometheus list-datasources'.`).
				flag("start", "start", "Start time "+timeUsage).flag("end", "end", "End time (RFC3339, unix, or 'now')").
				complete("datasource", ds).template("{{range .data}}{{.}}\n{{end}}").notes(promNotes),
		},
		operations.PrometheusGetLabelValues.ID: {
			run("prometheus label-values", "Get all values for a label").args("datasource", "label").long(`
Get all values for a Prometheus label.

Use label '__name__' to discover metric names. Use --contains and --limit for
broad labels, then query a metric after checking labels with
'panda prometheus labels <datasource>'.`).
				flag("start", "start", "Start time "+timeUsage).flag("end", "end", "End time (RFC3339, unix, or 'now')").
				option("contains", "string", "Case-insensitive substring filter applied before printing").
				option("limit", "integer", "Maximum values to print after filtering (0 = all)").
				complete("datasource", ds).template(promValues).notes(promNotes),
		},
	}
}

const workflowLong = `Dispatch GitHub Actions workflows through the proxy. Only workflows the
proxy operator has configured, and that you have been granted, are available,
and each accepts only the inputs it declares.

Examples:
  panda workflow list
  panda workflow run <id> --input mode=full
  panda workflow run <id> --input-file client_config=clients.yaml --wait
  panda workflow status <id> <run-id>`

const workflowInput = `{{if .value}}fixed to {{printf "%q" .value}}{{else if .enum}}one of {{join .enum ", "}}{{else if .pattern}}matching {{.pattern}}{{else if .format}}{{.format}} checked against a schema{{end}}` +
	`{{if .required}}{{if or .value .enum .pattern .format}}; {{end}}required{{end}}` +
	`{{if .description}}{{if or .value .enum .pattern .format .required}}; {{end}}{{.description}}{{end}}`

func workflowCommands() map[string][]*spec {
	return map[string][]*spec{
		operations.WorkflowsList.ID: {
			run("workflow list", "List the workflows you may dispatch and their inputs").template(`{{if not .workflows}}No workflows are available to you.
{{else}}{{range $i, $w := .workflows}}{{if $i}}
{{end}}{{.id}}  {{.repository}}/{{.workflow}}@{{.ref}}
{{if .description}}  {{.description}}
{{end}}{{range .inputs}}  --input {{.name}}  ` + workflowInput + `
{{end}}{{end}}{{end}}`),
		},
		operations.WorkflowsRunStatus.ID: {
			run("workflow status", "Check the status of a workflow run").args("workflow", "run_id").
				template("run={{.run_id}} status={{.status}} conclusion={{.conclusion}} url={{.html_url}}\n"),
		},
	}
}
