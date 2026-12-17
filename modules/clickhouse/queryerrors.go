package clickhouse

import "strings"

type QueryErrorClass int

const (
	QueryErrorUnknown QueryErrorClass = iota
	QueryErrorPrimaryKeyFilterRequired
	QueryErrorUnknownIdentifier
	QueryErrorNotAggregate
	QueryErrorSyntax
	QueryErrorDatasourceNotFound
	QueryErrorDistributedJoinDenied
	QueryErrorUnknownTable
	QueryErrorUnknownFunction
	QueryErrorBadFunctionArguments
	QueryErrorIllegalAggregation
	QueryErrorAliasRequired
)

func ClassifyQueryError(message string) QueryErrorClass {
	normalized := strings.ToLower(message)

	switch {
	case strings.Contains(normalized, "index_not_used") ||
		strings.Contains(normalized, "force_primary_key") ||
		strings.Contains(normalized, "primary key") && strings.Contains(normalized, "not used"):
		return QueryErrorPrimaryKeyFilterRequired
	case strings.Contains(normalized, "unknown_identifier") ||
		strings.Contains(normalized, "unknown expression identifier") ||
		strings.Contains(normalized, "missing columns"):
		return QueryErrorUnknownIdentifier
	case strings.Contains(normalized, "not_an_aggregate"):
		return QueryErrorNotAggregate
	case strings.Contains(normalized, "syntax_error"):
		return QueryErrorSyntax
	case strings.Contains(normalized, "clickhouse datasource") && strings.Contains(normalized, "not found"):
		return QueryErrorDatasourceNotFound
	case strings.Contains(normalized, "distributed_in_join_subquery_denied") ||
		strings.Contains(normalized, "double-distributed in/join subqueries"):
		return QueryErrorDistributedJoinDenied
	case strings.Contains(normalized, "unknown_table") ||
		strings.Contains(normalized, "unknown_database") ||
		strings.Contains(normalized, "database ") && strings.Contains(normalized, " does not exist") ||
		strings.Contains(normalized, "unknown table expression identifier"):
		return QueryErrorUnknownTable
	case strings.Contains(normalized, "unknown_function") ||
		strings.Contains(normalized, "function with name") && strings.Contains(normalized, "does not exist"):
		return QueryErrorUnknownFunction
	case strings.Contains(normalized, "bad_arguments") ||
		strings.Contains(normalized, "cannot work with") ||
		strings.Contains(normalized, "cannot_parse_quoted_string"):
		return QueryErrorBadFunctionArguments
	case strings.Contains(normalized, "illegal_aggregation") ||
		strings.Contains(normalized, "aggregate function") && strings.Contains(normalized, "inside another aggregate function"):
		return QueryErrorIllegalAggregation
	case strings.Contains(normalized, "alias_required") ||
		strings.Contains(normalized, "requires alias") ||
		strings.Contains(normalized, "no alias for subquery"):
		return QueryErrorAliasRequired
	}

	return QueryErrorUnknown
}
