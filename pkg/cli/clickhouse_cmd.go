package cli

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

var clickhouseCmd = &cobra.Command{
	GroupID: groupDirect,
	Use:     "clickhouse",
	Short:   "Query ClickHouse databases",
	Long: `Execute SQL queries against ClickHouse datasources.

Datasource names come from 'panda datasources'; query syntax rules for a
dataset come from 'panda datasets <name>'. Use 'panda search examples "<topic>"'
for query patterns and 'panda schema' for table names, columns, and keys.
Queries return TabSeparatedWithNames — see 'panda clickhouse query --help'
for the pandas recipe and --param binding.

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

		return runClickHouseOperation(cmd, "clickhouse.query", args[0], args[1], false)
	},
}

func init() {
	rootCmd.AddCommand(clickhouseCmd)

	clickhouseCmd.AddCommand(clickhouseListDatasourcesCmd)
	clickhouseCmd.AddCommand(clickhouseQueryCmd)
	clickhouseCmd.AddCommand(clickhouseQueryRawCmd)

	clickhouseQueryCmd.ValidArgsFunction = completeDatasourceNames("clickhouse")
	clickhouseQueryRawCmd.ValidArgsFunction = completeDatasourceNames("clickhouse")

	// The type lives in the SQL as a {name:Type} placeholder; ClickHouse parses
	// each value against it, so the flag always carries string values. The bare
	// 'panda clickhouse <datasource> <sql>' form takes the flag too.
	clickhouseCmd.Flags().StringArray("param", nil, paramFlagUsage)
	clickhouseQueryCmd.Flags().StringArray("param", nil, paramFlagUsage)
	clickhouseQueryRawCmd.Flags().StringArray("param", nil, paramFlagUsage)
}

const paramFlagUsage = "Bind a query parameter, repeatable: --param name=value; declare the type in the SQL as {name:Type}"

var clickHouseParamNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// parseClickHouseParams turns repeated --param name=value flags into the
// parameters map the clickhouse.query and clickhouse.query_raw operations
// expect. Values stay strings: ClickHouse parses each one against the
// {name:Type} placeholder declared in the SQL.
func parseClickHouseParams(values []string) (map[string]any, error) {
	if len(values) == 0 {
		return nil, nil
	}

	params := make(map[string]any, len(values))
	for _, value := range values {
		name, val, found := strings.Cut(value, "=")
		if !found {
			return nil, fmt.Errorf("invalid --param %q: expected name=value", value)
		}
		if !clickHouseParamNameRe.MatchString(name) {
			return nil, fmt.Errorf("invalid --param %q: name must match [A-Za-z_][A-Za-z0-9_]*", value)
		}
		if _, dup := params[name]; dup {
			return nil, fmt.Errorf("duplicate --param %q: bind each name once", name)
		}
		params[name] = val
	}
	return params, nil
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

var clickhouseQueryCmd = &cobra.Command{
	Use:   "query <datasource> <sql>",
	Short: "Execute a SQL query",
	Long: `Execute a SQL query against a ClickHouse datasource.

Datasource names come from 'panda datasources' or 'panda clickhouse list-datasources'.
Read 'panda datasets <name>' for a dataset's query syntax rules, use
'panda search examples "<topic>"' for query patterns, and
'panda schema <cluster> <database> <table>' to inspect a table before querying it.

Output is TabSeparatedWithNames: a header row, then one line per row, unless
the SQL sets its own FORMAT clause. For pandas:

  pd.read_csv(io.StringIO(out), sep="\t", na_values=[r"\N", "nan", "-nan"],
              keep_default_na=False, quoting=csv.QUOTE_NONE)

NULL arrives as \N and IEEE NaN as nan/-nan, and values are unquoted — hence
the na_values and quoting=QUOTE_NONE; DateTime columns stay strings until
pd.to_datetime. Escaped sequences (\t, \n, \\) inside string values arrive
verbatim; use FORMAT CSVWithNames when string fidelity matters. '-o json'
instead returns column metadata plus rows with every value as a string (NULL
as \N) — cast numbers before comparing them.

Bind values with repeatable --param name=value flags and {name:Type}
placeholders in the SQL instead of interpolating values into it. Parameter
values travel as URL query parameters, so keep them short; large values
belong in the SQL body (operation requests cap at 1 MiB through hosted
servers).

Examples:
  panda clickhouse query <datasource> "SHOW DATABASES"
  panda clickhouse query <datasource> "SELECT count() FROM t WHERE d >= {from_time:DateTime}" --param "from_time=2026-12-16 00:00:00"
  panda clickhouse query-raw <datasource> "SELECT 1"`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runClickHouseOperation(cmd, "clickhouse.query", args[0], args[1], false)
	},
}

var clickhouseQueryRawCmd = &cobra.Command{
	Use:   "query-raw <datasource> <sql>",
	Short: "Execute a SQL query and return raw rows (always JSON)",
	Long: `Execute a SQL query and return raw rows as JSON.

Keep result sets bounded: aggregate in SQL or add a LIMIT when inspecting rows.
For cross-source analysis, run separate bounded queries and combine them in a
client-side step instead of dumping unbounded rows through shell JSON.
Every value in the returned rows arrives as a string (NULL arrives as \N);
cast numbers before comparing them.`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runClickHouseOperation(cmd, "clickhouse.query_raw", args[0], args[1], true)
	},
}

func runClickHouseOperation(cmd *cobra.Command, operationID, datasource, sql string, raw bool) error {
	args := map[string]any{
		"datasource": datasource,
		"sql":        sql,
	}
	// All three clickhouse query forms carry --param.
	values, err := cmd.Flags().GetStringArray("param")
	if err != nil {
		return err
	}
	params, err := parseClickHouseParams(values)
	if err != nil {
		return err
	}
	if params != nil {
		args["parameters"] = params
	}

	response, err := serverOperationRaw(commandContext(cmd), operationID, args)
	if err != nil {
		return wrapClickHouseError(err)
	}

	if raw {
		return printClickHouseJSON(response.Body, true)
	}

	if isJSON() {
		return printClickHouseJSON(response.Body, false)
	}

	fmt.Print(string(response.Body))
	return nil
}

// clickHouseUnknownTableHint sits next to the datasource (rather than in the
// generic error helper) and replaces the misleading generic 404 hint that a
// ClickHouse unknown-table/database error would otherwise surface.
const clickHouseUnknownTableHint = "ClickHouse could not find that table. List real tables with 'panda schema <cluster>'."

// wrapClickHouseError swaps the generic status hint for a table-specific hint
// when ClickHouse reports an unknown table/database. ClickHouse returns these
// as HTTP 404, whose generic hint would wrongly suggest the datasource itself
// is missing.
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

func printClickHouseJSON(data []byte, raw bool) error {
	columns, rows, err := parseClickHouseTSV(data)
	if err != nil {
		return fmt.Errorf("parsing ClickHouse TSV response: %w", err)
	}

	if raw {
		matrix := make([][]string, 0, len(rows))
		matrix = append(matrix, rows...)

		return printJSON(map[string]any{
			"columns": columns,
			"rows":    matrix,
		})
	}

	items := make([]map[string]string, 0, len(rows))
	for _, row := range rows {
		item := make(map[string]string, len(columns))
		for idx, column := range columns {
			if idx < len(row) {
				item[column] = row[idx]
			}
		}

		items = append(items, item)
	}

	return printJSON(map[string]any{
		"columns": columns,
		"rows":    items,
	})
}

func parseClickHouseTSV(data []byte) ([]string, [][]string, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil, nil
	}

	reader := csv.NewReader(bytes.NewReader(trimmed))
	reader.Comma = '\t'
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	records, err := reader.ReadAll()
	if err != nil {
		return nil, nil, err
	}
	if len(records) == 0 {
		return nil, nil, nil
	}

	return records[0], records[1:], nil
}
