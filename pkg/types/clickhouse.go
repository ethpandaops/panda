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

// IsBinaryClickHouseOutputFormat reports whether format produces a binary
// payload. Binary output can only be consumed by redirecting a file, which
// is a CLI capability: agent surfaces (MCP, hosted operations) must not
// request it, because their response paths are text-only.
func IsBinaryClickHouseOutputFormat(format string) bool {
	return format == "Parquet" || format == "ArrowStream"
}

// Format notes for consumers:
//   - Parquet and ArrowStream map FixedString hash columns (block_root,
//     pubkeys, tx hashes) to typed strings only when the server sends
//     output_format_parquet_fixed_string_as_fixed_byte_array=0 — which the
//     clickhouse.query handler sets for these formats. With a SQL FORMAT
//     clause instead of --format, those columns arrive as untyped binary.
//   - ArrowStream maps DateTime to epoch-seconds uint32 (Parquet maps it to
//     a UTC timestamp); cast to DateTime64 in SQL when the type matters,
//     and read the stream with pyarrow.ipc.open_stream.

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
