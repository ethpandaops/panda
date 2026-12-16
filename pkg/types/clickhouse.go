package types

import "strings"

// ClickHouseOutputFormats are the formats 'panda clickhouse query --format'
// accepts. TabSeparatedWithNames is the default; the rest are passthrough
// formats for programmatic consumers — ArrowStream and Parquet for typed
// columnar handoff, JSONEachRow for streaming, CSVWithNames for
// spreadsheet-shaped output.
var ClickHouseOutputFormats = []string{
	"TabSeparatedWithNames",
	"CSVWithNames",
	"JSONEachRow",
	"JSONCompactEachRowWithNamesAndTypes",
	"ArrowStream",
	"Parquet",
}

// IsValidClickHouseOutputFormat reports whether format is an allowed
// --format value. Matching is exact: ClickHouse format names are
// case-sensitive.
func IsValidClickHouseOutputFormat(format string) bool {
	for _, f := range ClickHouseOutputFormats {
		if f == format {
			return true
		}
	}
	return false
}

// ClickHouseOutputFormatList renders the allowed formats for error messages.
func ClickHouseOutputFormatList() string {
	return strings.Join(ClickHouseOutputFormats, ", ")
}
