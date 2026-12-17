package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var clickhouseCmd = &cobra.Command{
	GroupID: groupDirect,
	Use:     "clickhouse",
	Short:   "Query ClickHouse databases",
	Long: `Execute SQL queries against ClickHouse datasources.

Datasource names come from 'panda datasources'; query syntax rules for a
dataset come from 'panda datasets <name>'. Use 'panda search examples "<topic>"'
for query patterns and 'panda schema' for table names, columns, and keys.

Examples:
  panda clickhouse list-datasources
  panda clickhouse query-raw <datasource> "SHOW DATABASES"
  panda clickhouse <datasource> "SELECT 1"`,
	Args: cobra.MaximumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return cmd.Help()
		}

		if len(args) != 2 {
			return fmt.Errorf("expected <datasource> and <sql>: panda clickhouse <datasource> \"<SQL>\"")
		}

		return clickhouseQueryCmd.RunE(cmd, args)
	},
}

func init() {
	rootCmd.AddCommand(clickhouseCmd)

	clickhouseCmd.AddCommand(clickhouseListDatasourcesCmd)
	clickhouseCmd.AddCommand(clickhouseQueryCmd)
	clickhouseCmd.AddCommand(clickhouseQueryRawCmd)

	Skip(operations.ClickHouseQueryRaw, "panda clickhouse query-raw renders clickhouse.query as columns and rows, so no command runs this duplicate of it")

	clickhouseQueryCmd.ValidArgsFunction = completeDatasourceNames("clickhouse")
	clickhouseQueryRawCmd.ValidArgsFunction = completeDatasourceNames("clickhouse")
}

var clickhouseListDatasourcesCmd = &cobra.Command{
	Use:   "list-datasources",
	Short: "List available ClickHouse datasources",
	RunE: func(cmd *cobra.Command, _ []string) error {
		response, err := runServerOperation(cmd, "clickhouse.list_datasources", map[string]any{})
		if err != nil {
			return err
		}

		return printDatasourceList(response)
	},
}

var clickhouseQueryCmd = clickHouseCommand(&cobra.Command{
	Use:   "query <datasource> <sql>",
	Short: "Execute a SQL query",
	Long: `Execute a SQL query against a ClickHouse datasource and print the rows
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
  panda clickhouse query-raw <datasource> "SELECT 1"`,
	Args: cobra.ExactArgs(2),
}, printClickHouseRows)

var clickhouseQueryRawCmd = clickHouseCommand(&cobra.Command{
	Use:   "query-raw <datasource> <sql>",
	Short: "Execute a SQL query and print its rows as JSON columns and rows",
	Long: `Execute a SQL query and print the rows as JSON: {"columns": [...], "rows": [[...]]}.
When the SQL names another FORMAT, the rows are printed as ClickHouse answered;
with --json only a JSON format is printed, and any other is an error.

Keep result sets bounded: aggregate in SQL or add a LIMIT when inspecting rows.
For cross-source analysis, run separate bounded queries and combine them in a
client-side step instead of dumping unbounded rows through shell JSON.`,
	Args: cobra.ExactArgs(2),
}, printClickHouseTable)

func clickHouseCommand(cmd *cobra.Command, render func(operations.Media) error) *cobra.Command {
	adapt(cmd, operations.ClickHouseQuery, func(args []string) (operations.ClickHouseQueryArgs, error) {
		return operations.ClickHouseQueryArgs{Datasource: args[0], SQL: args[1]}, nil
	}, render)

	run := cmd.RunE
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return wrapClickHouseError(run(cmd, args))
	}

	return cmd
}

const clickHouseUnknownTableHint = "ClickHouse could not find that table. List real tables with 'panda schema <cluster>'."

func wrapClickHouseError(err error) error {
	var apiErr *apiError
	if !errors.As(err, &apiErr) || !isUnknownClickHouseTableError(apiErr.Message) {
		return err
	}

	return fmt.Errorf("HTTP %d: %s\n\n  hint: %s", apiErr.Status, apiErr.Message, clickHouseUnknownTableHint)
}

func isUnknownClickHouseTableError(message string) bool {
	lower := strings.ToLower(message)

	return strings.Contains(lower, "unknown table") ||
		strings.Contains(lower, "unknown_table") ||
		strings.Contains(lower, "unknown database") ||
		strings.Contains(lower, "unknown_database")
}

func printClickHouseRows(media operations.Media) error {
	if isJSON() {
		return printClickHouseJSON(media)
	}

	return writeMedia(media)
}

func printClickHouseTable(media operations.Media) error {
	if format := media.Header.Get(operations.ClickHouseFormatHeader); isJSON() || format == "" || format == operations.ClickHouseDefaultFormat {
		return printClickHouseJSON(media)
	}

	return writeMedia(media)
}

func printClickHouseJSON(media operations.Media) error {
	switch format := media.Header.Get(operations.ClickHouseFormatHeader); {
	case format == "":
		return errors.New("the server did not say which format ClickHouse answered in, so the rows cannot be read as columns and rows; upgrade the panda server")
	case strings.HasPrefix(format, "JSON") || format == "NDJSON":
		return writeMedia(media)
	case format != operations.ClickHouseDefaultFormat:
		return fmt.Errorf("ClickHouse answered in %s, which is not JSON; drop --json, or drop the FORMAT clause to get columns and rows", format)
	}

	data, err := io.ReadAll(media.Body)
	if err != nil {
		return err
	}

	columns, rows := parseTabSeparated(data)

	return printJSON(map[string]any{"columns": columns, "rows": rows})
}

func parseTabSeparated(data []byte) ([]any, [][]any) {
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if lines[0] == "" {
		return []any{}, [][]any{}
	}

	rows := make([][]any, 0, len(lines)-1)
	for _, line := range lines[1:] {
		rows = append(rows, unescapeFields(line))
	}

	return unescapeFields(lines[0]), rows
}

var tabSeparatedEscapes = strings.NewReplacer(
	`\\`, `\`, `\t`, "\t", `\n`, "\n", `\r`, "\r", `\0`, "\x00", `\b`, "\b", `\f`, "\f", `\'`, "'",
)

func unescapeFields(line string) []any {
	fields := strings.Split(line, "\t")
	values := make([]any, len(fields))

	for i, field := range fields {
		if field != `\N` {
			values[i] = tabSeparatedEscapes.Replace(field)
		}
	}

	return values
}
