package clickhouse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
)

// Pre-compiled regexes for schema parsing.
var (
	// validIdentifier matches valid ClickHouse table/column identifiers.
	validIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	// validDatabaseIdentifier matches ClickHouse database names. Unlike table and
	// column identifiers, database names can contain hyphens (per-devnet databases
	// like `glamsterdam-devnet-6`). The name is always backtick-quoted at the query
	// site, so injection safety rests on this allow-list excluding the backtick and
	// every other quoting/statement character — hence a strict character class
	// rather than escaping.
	validDatabaseIdentifier = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

	// enginePattern extracts the engine name from a CREATE TABLE statement.
	enginePattern = regexp.MustCompile(`ENGINE\s*=\s*(\w+)`)

	// tableCommentPattern extracts the table comment from a CREATE TABLE statement.
	tableCommentPattern = regexp.MustCompile(`COMMENT\s+'([^']*)'`)

	// columnPattern extracts column name and type from a column definition line.
	columnPattern = regexp.MustCompile("(?m)^\\s*`([^`]+)`\\s+([^,\\n]+)")

	// columnCommentPattern extracts the comment from a column definition.
	columnCommentPattern = regexp.MustCompile(`COMMENT\s+'([^']*)'`)

	// defaultPattern extracts the default expression from a column definition.
	defaultPattern = regexp.MustCompile(`(DEFAULT|MATERIALIZED|ALIAS)\s+([^,\n]+?)(?:\s+(?:CODEC|COMMENT|$))`)
)

const schemaQueryTimeout = 60 * time.Second

type discoveredTable struct {
	Name     string
	Database string
}

// TableColumn represents a column in a ClickHouse table.
type TableColumn struct {
	Name         string `json:"name"`
	Type         string `json:"type"`
	Comment      string `json:"comment,omitempty"`
	DefaultType  string `json:"default_type,omitempty"`
	DefaultValue string `json:"default_value,omitempty"`
}

// TableSchema is the full schema of a ClickHouse table identified by (Database, Name).
type TableSchema struct {
	Database        string        `json:"database"`
	Name            string        `json:"name"`
	Engine          string        `json:"engine,omitempty"`
	PartitionBy     string        `json:"partition_by,omitempty"`
	OrderBy         string        `json:"order_by,omitempty"`
	PrimaryKey      string        `json:"primary_key,omitempty"`
	Columns         []TableColumn `json:"columns"`
	CreateStatement string        `json:"create_statement,omitempty"`
	Comment         string        `json:"comment,omitempty"`
}

// ClusterTables holds tables for a ClickHouse cluster, keyed by "<database>.<name>".
type ClusterTables struct {
	ClusterName string                  `json:"cluster_name"`
	Tables      map[string]*TableSchema `json:"tables"`
	LastUpdated time.Time               `json:"last_updated"`
}

func tableKey(database, name string) string {
	return database + "." + name
}

// requireCallerDatasource fails unless the caller can see a ClickHouse
// datasource with this name. The error names only the caller's own ClickHouse
// datasources.
func (m *Module) requireCallerDatasource(ctx context.Context, name string) error {
	if m.caller.Datasources == nil || m.caller.ClickHouseQuery == nil {
		return errors.New("ClickHouse schema reads are not available: no caller is set")
	}

	datasources, err := m.caller.Datasources(ctx)
	if err != nil {
		return fmt.Errorf("listing datasources: %w", err)
	}

	available := make([]string, 0, len(datasources))

	for _, ds := range datasources {
		if ds.Type != "clickhouse" {
			continue
		}

		if ds.Name == name {
			return nil
		}

		available = append(available, ds.Name)
	}

	if len(available) == 0 {
		return fmt.Errorf("cluster %q not found: no ClickHouse datasources are available to you", name)
	}

	sort.Strings(available)

	return fmt.Errorf("cluster %q not found: available clusters are %s", name, strings.Join(available, ", "))
}

// fetchTablesInCluster lists tables live, optionally limited to one database.
// The returned schemas contain only table identity; fetchTableInCluster reads
// full details.
func (m *Module) fetchTablesInCluster(ctx context.Context, datasourceName, database string) (*ClusterTables, error) {
	var (
		discovered []discoveredTable
		err        error
	)

	if strings.TrimSpace(database) != "" {
		names, listErr := m.fetchTablesFromDatabase(ctx, datasourceName, database)
		if listErr != nil {
			return nil, listErr
		}

		discovered = make([]discoveredTable, 0, len(names))
		for _, name := range names {
			discovered = append(discovered, discoveredTable{Name: name, Database: database})
		}
	} else {
		discovered, err = m.fetchTableList(ctx, datasourceName)
		if err != nil {
			return nil, err
		}
	}

	cluster := &ClusterTables{
		ClusterName: datasourceName,
		Tables:      make(map[string]*TableSchema, len(discovered)),
		LastUpdated: time.Now().UTC(),
	}

	for _, dt := range discovered {
		cluster.Tables[tableKey(dt.Database, dt.Name)] = &TableSchema{
			Database: dt.Database,
			Name:     dt.Name,
		}
	}

	return cluster, nil
}

// fetchTableInCluster reads one table's schema live.
func (m *Module) fetchTableInCluster(ctx context.Context, datasourceName, database, tableName string) (*TableSchema, error) {
	schema, err := m.fetchTableSchema(ctx, datasourceName, tableName, database)
	if err != nil {
		return nil, err
	}

	schema.Database = database

	if shouldFetchLocalBackingKeys(schema) {
		localSchema, err := m.fetchLocalBackingTableSchema(ctx, datasourceName, discoveredTable{
			Name:     tableName,
			Database: database,
		})
		if err != nil {
			m.log.WithError(err).WithFields(logrus.Fields{
				"cluster":  datasourceName,
				"database": database,
				"table":    tableName,
			}).Debug("Failed to fetch live local backing table key clauses")
		} else {
			copyMissingKeyClauses(schema, localSchema)
		}
	}

	return schema, nil
}

func shouldFetchLocalBackingKeys(schema *TableSchema) bool {
	if schema == nil || !strings.EqualFold(schema.Engine, "Distributed") {
		return false
	}

	return schema.PartitionBy == "" || schema.OrderBy == "" || schema.PrimaryKey == ""
}

func (m *Module) fetchLocalBackingTableSchema(
	ctx context.Context,
	datasourceName string,
	dt discoveredTable,
) (*TableSchema, error) {
	localName, ok := localBackingTableName(dt.Name)
	if !ok {
		return nil, fmt.Errorf("table %q has no local backing-table convention", dt.Name)
	}

	return m.fetchTableSchema(ctx, datasourceName, localName, dt.Database)
}

func localBackingTableName(tableName string) (string, bool) {
	if tableName == "" || strings.HasSuffix(tableName, "_local") {
		return "", false
	}

	return tableName + "_local", true
}

func copyMissingKeyClauses(schema, localSchema *TableSchema) {
	if schema == nil || localSchema == nil {
		return
	}

	if schema.PartitionBy == "" {
		schema.PartitionBy = localSchema.PartitionBy
	}

	if schema.OrderBy == "" {
		schema.OrderBy = localSchema.OrderBy
	}

	if schema.PrimaryKey == "" {
		schema.PrimaryKey = localSchema.PrimaryKey
	}
}

type clickhouseJSONMeta struct {
	Name string `json:"name"`
}

type clickhouseJSONResponse struct {
	Meta []clickhouseJSONMeta `json:"meta"`
	Data []map[string]any     `json:"data"`
	Rows int                  `json:"rows"`
	Err  *clickhouseJSONError `json:"error,omitempty"`
}

type clickhouseJSONError struct {
	Message string `json:"message"`
	Code    int    `json:"code"`
}

func pickColumn(meta []clickhouseJSONMeta, preferred string) string {
	if preferred != "" {
		for _, m := range meta {
			if m.Name == preferred {
				return m.Name
			}
		}
	}

	if len(meta) > 0 {
		return meta[0].Name
	}

	return ""
}

func asString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

func (m *Module) queryJSON(ctx context.Context, datasourceName, sql string) (*clickhouseJSONResponse, error) {
	if datasourceName == "" {
		return nil, fmt.Errorf("datasource name is required")
	}

	reqCtx, cancel := context.WithTimeout(ctx, schemaQueryTimeout)
	defer cancel()

	params := url.Values{"default_format": {"JSON"}}

	body, err := m.caller.ClickHouseQuery(reqCtx, datasourceName, sql, params)
	if err != nil {
		return nil, err
	}

	var result clickhouseJSONResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}

	if result.Err != nil {
		return nil, fmt.Errorf("query error (%d): %s", result.Err.Code, result.Err.Message)
	}

	return &result, nil
}

// fetchTableList discovers tables for a datasource by merging the default
// database (SHOW TABLES) with every other non-system database. A cluster can
// hold data in both at once — e.g. a populated default database plus
// per-dataset databases — so short-circuiting on a non-empty default database
// would hide the others. Each source failing alone is tolerated; both
// failing is an error.
func (m *Module) fetchTableList(ctx context.Context, datasourceName string) ([]discoveredTable, error) {
	defaultTables, defaultErr := m.fetchTableListDefault(ctx, datasourceName)
	if defaultErr != nil {
		m.log.WithError(defaultErr).WithField("datasource", datasourceName).
			Warn("Default-database table discovery failed")
	}

	databaseTables, databasesErr := m.fetchTableListFromSystemTables(ctx, datasourceName)
	if databasesErr != nil {
		m.log.WithError(databasesErr).WithField("datasource", datasourceName).
			Warn("Per-database table discovery failed")
	}

	if defaultErr != nil && databasesErr != nil {
		return nil, fmt.Errorf("discovering tables: %w", errors.Join(defaultErr, databasesErr))
	}

	seen := make(map[string]bool, len(defaultTables)+len(databaseTables))
	merged := make([]discoveredTable, 0, len(defaultTables)+len(databaseTables))

	for _, t := range append(defaultTables, databaseTables...) {
		key := t.Database + "\x00" + t.Name
		if seen[key] {
			continue
		}

		seen[key] = true

		merged = append(merged, t)
	}

	return merged, nil
}

// fetchTableListDefault fetches tables from the cluster's default database via
// SHOW TABLES, resolving the database name via currentDatabase() so each entry
// carries an explicit Database.
func (m *Module) fetchTableListDefault(ctx context.Context, datasourceName string) ([]discoveredTable, error) {
	dbResult, err := m.queryJSON(ctx, datasourceName, "SELECT currentDatabase() AS db")
	if err != nil {
		return nil, fmt.Errorf("resolving current database: %w", err)
	}

	currentDB := ""
	if len(dbResult.Data) > 0 {
		col := pickColumn(dbResult.Meta, "db")
		currentDB = strings.TrimSpace(asString(dbResult.Data[0][col]))
	}

	result, err := m.queryJSON(ctx, datasourceName, "SHOW TABLES")
	if err != nil {
		return nil, fmt.Errorf("executing SHOW TABLES: %w", err)
	}

	column := pickColumn(result.Meta, "name")
	if column == "" {
		return nil, fmt.Errorf("SHOW TABLES response missing columns")
	}

	tables := make([]discoveredTable, 0, len(result.Data))
	for _, row := range result.Data {
		tableName := strings.TrimSpace(asString(row[column]))
		if tableName == "" {
			continue
		}

		if strings.HasSuffix(tableName, "_local") {
			continue
		}

		tables = append(tables, discoveredTable{Name: tableName, Database: currentDB})
	}

	return tables, nil
}

// systemDatabaseBlacklist contains databases to skip during per-network discovery.
var systemDatabaseBlacklist = map[string]bool{
	"system":                         true,
	"information_schema":             true,
	"INFORMATION_SCHEMA":             true,
	"default":                        true,
	"_temporary_and_external_tables": true,
}

// fetchTableListFromSystemTables emits one discoveredTable per (database, table)
// for every non-system database. Used when the cluster has no default database.
func (m *Module) fetchTableListFromSystemTables(ctx context.Context, datasourceName string) ([]discoveredTable, error) {
	databases, err := m.fetchDatabases(ctx, datasourceName)
	if err != nil {
		return nil, fmt.Errorf("discovering databases: %w", err)
	}

	if len(databases) == 0 {
		return nil, nil
	}

	tables := make([]discoveredTable, 0, 256)

	for _, db := range databases {
		dbTables, err := m.fetchTablesFromDatabase(ctx, datasourceName, db)
		if err != nil {
			m.log.WithError(err).WithField("database", db).Debug("Failed to list tables from database")

			continue
		}

		for _, name := range dbTables {
			tables = append(tables, discoveredTable{Name: name, Database: db})
		}
	}

	return tables, nil
}

// fetchDatabases returns non-system database names from a ClickHouse cluster.
func (m *Module) fetchDatabases(ctx context.Context, datasourceName string) ([]string, error) {
	result, err := m.queryJSON(ctx, datasourceName, "SHOW DATABASES")
	if err != nil {
		return nil, fmt.Errorf("executing SHOW DATABASES: %w", err)
	}

	column := pickColumn(result.Meta, "name")
	if column == "" {
		return nil, fmt.Errorf("SHOW DATABASES response missing columns")
	}

	databases := make([]string, 0, len(result.Data))
	for _, row := range result.Data {
		db := strings.TrimSpace(asString(row[column]))
		if db == "" || systemDatabaseBlacklist[db] {
			continue
		}

		databases = append(databases, db)
	}

	return databases, nil
}

// fetchTablesFromDatabase lists tables in a specific database.
func (m *Module) fetchTablesFromDatabase(ctx context.Context, datasourceName, database string) ([]string, error) {
	if err := validateDatabaseIdentifier(database); err != nil {
		return nil, fmt.Errorf("validating database name: %w", err)
	}

	query := fmt.Sprintf("SHOW TABLES FROM `%s`", database)

	result, err := m.queryJSON(ctx, datasourceName, query)
	if err != nil {
		return nil, fmt.Errorf("executing SHOW TABLES FROM %s: %w", database, err)
	}

	column := pickColumn(result.Meta, "name")
	if column == "" {
		return nil, fmt.Errorf("SHOW TABLES FROM %s response missing columns", database)
	}

	tables := make([]string, 0, len(result.Data))
	for _, row := range result.Data {
		name := strings.TrimSpace(asString(row[column]))
		if name == "" {
			continue
		}

		if strings.HasSuffix(name, "_local") {
			continue
		}

		tables = append(tables, name)
	}

	return tables, nil
}

// validateIdentifier validates a ClickHouse table/column identifier to prevent SQL injection.
func validateIdentifier(name string) error {
	if !validIdentifier.MatchString(name) {
		return fmt.Errorf("invalid identifier %q: must match [A-Za-z_][A-Za-z0-9_]*", name)
	}

	return nil
}

// validateDatabaseIdentifier validates a ClickHouse database name. Database names
// permit hyphens (per-devnet databases like `glamsterdam-devnet-6`); the value is
// backtick-quoted at the query site, so the allow-list is what prevents injection.
func validateDatabaseIdentifier(name string) error {
	if !validDatabaseIdentifier.MatchString(name) {
		return fmt.Errorf("invalid database name %q: must match [A-Za-z0-9_-]", name)
	}

	return nil
}

// fetchTableSchema fetches the schema for a specific table.
// When database is non-empty, the query is qualified as `database`.`table`.
func (m *Module) fetchTableSchema(
	ctx context.Context,
	datasourceName string,
	tableName string,
	database string,
) (*TableSchema, error) {
	if err := validateIdentifier(tableName); err != nil {
		return nil, fmt.Errorf("validating table name: %w", err)
	}

	query := fmt.Sprintf("SHOW CREATE TABLE `%s`", tableName)
	if database != "" {
		if err := validateDatabaseIdentifier(database); err != nil {
			return nil, fmt.Errorf("validating database name: %w", err)
		}

		query = fmt.Sprintf("SHOW CREATE TABLE `%s`.`%s`", database, tableName)
	}

	result, err := m.queryJSON(ctx, datasourceName, query)
	if err != nil {
		return nil, fmt.Errorf("executing SHOW CREATE TABLE: %w", err)
	}

	if len(result.Data) == 0 {
		return nil, fmt.Errorf("empty CREATE TABLE statement for table %s", tableName)
	}

	column := pickColumn(result.Meta, "")
	if column == "" {
		return nil, fmt.Errorf("SHOW CREATE TABLE response missing columns")
	}

	createStmt := strings.TrimSpace(asString(result.Data[0][column]))

	if createStmt == "" {
		return nil, fmt.Errorf("empty CREATE TABLE statement for table %s", tableName)
	}

	return parseCreateTable(tableName, createStmt)
}

// parseCreateTable parses SHOW CREATE TABLE output to extract schema info.
func parseCreateTable(tableName, createStmt string) (*TableSchema, error) {
	schema := &TableSchema{
		Name:            tableName,
		CreateStatement: createStmt,
		Columns:         make([]TableColumn, 0, 32),
	}

	// Extract columns from the CREATE TABLE statement.
	// Find the content between the first ( and the matching ).
	startIdx := strings.Index(createStmt, "(")
	if startIdx == -1 {
		return schema, nil
	}

	// Find matching closing parenthesis.
	depth := 0
	endIdx := -1

outerLoop:
	for i := startIdx; i < len(createStmt); i++ {
		switch createStmt[i] {
		case '(':
			depth++
		case ')':
			depth--

			if depth == 0 {
				endIdx = i

				break outerLoop
			}
		}
	}

	if endIdx == -1 {
		return schema, nil
	}

	columnsSection := createStmt[startIdx+1 : endIdx]

	// Extract engine and table comment from the suffix after the column definitions.
	// This avoids matching column-level COMMENT clauses inside the parentheses.
	suffix := createStmt[endIdx:]

	if matches := enginePattern.FindStringSubmatch(suffix); len(matches) > 1 {
		schema.Engine = matches[1]
	}

	if matches := tableCommentPattern.FindStringSubmatch(suffix); len(matches) > 1 {
		schema.Comment = matches[1]
	}

	schema.PartitionBy = extractCreateClause(suffix, "PARTITION BY")
	schema.OrderBy = extractCreateClause(suffix, "ORDER BY")
	schema.PrimaryKey = extractCreateClause(suffix, "PRIMARY KEY")

	// Parse each column definition.
	// Column format: `name` Type [DEFAULT expr] [CODEC(...)] [COMMENT 'comment'].

	lines := strings.Split(columnsSection, "\n")

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "INDEX") || strings.HasPrefix(line, "PROJECTION") {
			continue
		}

		colMatches := columnPattern.FindStringSubmatch(line)
		if len(colMatches) < 3 {
			continue
		}

		col := TableColumn{
			Name: colMatches[1],
			Type: strings.TrimSpace(colMatches[2]),
		}

		// Clean up the type - remove trailing commas and other clauses.
		col.Type = cleanColumnType(col.Type)

		// Extract comment.
		if commentMatches := columnCommentPattern.FindStringSubmatch(line); len(commentMatches) > 1 {
			col.Comment = commentMatches[1]
		}

		// Extract default.
		if defaultMatches := defaultPattern.FindStringSubmatch(line); len(defaultMatches) > 2 {
			col.DefaultType = defaultMatches[1]
			col.DefaultValue = strings.TrimSpace(defaultMatches[2])
		}

		schema.Columns = append(schema.Columns, col)
	}

	return schema, nil
}

var createClauseStopKeywords = []string{
	"PARTITION BY",
	"PRIMARY KEY",
	"ORDER BY",
	"SAMPLE BY",
	"TTL",
	"SETTINGS",
	"COMMENT",
}

func extractCreateClause(s, keyword string) string {
	_, keywordEnd, ok := findTopLevelKeyword(s, keyword, 0)
	if !ok {
		return ""
	}

	start := skipSpaces(s, keywordEnd)
	end := len(s)

	for _, stop := range createClauseStopKeywords {
		if strings.EqualFold(stop, keyword) {
			continue
		}

		stopStart, _, found := findTopLevelKeyword(s, stop, start)
		if found && stopStart < end {
			end = stopStart
		}
	}

	expr := strings.TrimSpace(s[start:end])
	expr = strings.TrimSuffix(expr, ";")
	expr = strings.TrimSuffix(strings.TrimSpace(expr), ",")

	return strings.TrimSpace(expr)
}

func findTopLevelKeyword(s, keyword string, from int) (int, int, bool) {
	depth := 0
	quoted := byte(0)

	for i := max(from, 0); i < len(s); i++ {
		ch := s[i]

		if quoted != 0 {
			if ch == '\\' && i+1 < len(s) {
				i++

				continue
			}

			if ch == quoted {
				quoted = 0
			}

			continue
		}

		switch ch {
		case '\'', '"', '`':
			quoted = ch
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				if end, ok := matchKeywordAt(s, i, keyword); ok {
					return i, end, true
				}
			}
		}
	}

	return 0, 0, false
}

func matchKeywordAt(s string, pos int, keyword string) (int, bool) {
	if pos > 0 && isIdentifierByte(s[pos-1]) {
		return 0, false
	}

	parts := strings.Fields(keyword)
	cur := pos

	for i, part := range parts {
		if i > 0 {
			if cur >= len(s) || !isSpaceByte(s[cur]) {
				return 0, false
			}

			cur = skipSpaces(s, cur)
		}

		if cur+len(part) > len(s) || !strings.EqualFold(s[cur:cur+len(part)], part) {
			return 0, false
		}

		cur += len(part)
	}

	if cur < len(s) && isIdentifierByte(s[cur]) {
		return 0, false
	}

	return cur, true
}

func skipSpaces(s string, pos int) int {
	for pos < len(s) && isSpaceByte(s[pos]) {
		pos++
	}

	return pos
}

func isSpaceByte(ch byte) bool {
	return ch == ' ' || ch == '\n' || ch == '\r' || ch == '\t'
}

func isIdentifierByte(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') ||
		(ch >= 'A' && ch <= 'Z') ||
		(ch >= '0' && ch <= '9') ||
		ch == '_'
}

// cleanColumnType removes trailing clauses from the column type.
func cleanColumnType(colType string) string {
	// Remove everything after DEFAULT, CODEC, COMMENT.
	for _, keyword := range []string{" DEFAULT", " CODEC", " COMMENT", " MATERIALIZED", " ALIAS"} {
		if idx := strings.Index(strings.ToUpper(colType), keyword); idx != -1 {
			colType = colType[:idx]
		}
	}

	// Remove trailing comma.
	colType = strings.TrimSuffix(strings.TrimSpace(colType), ",")

	return colType
}
