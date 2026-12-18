package cli

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

var (
	searchAllLimit        int
	searchExampleCategory string
	searchExampleDataset  string
	searchExampleLimit    int
	searchRunbookTag      string
	searchRunbookLimit    int
	searchEIPStatus       string
	searchEIPCategory     string
	searchEIPType         string
	searchEIPLimit        int
	searchSpecsFork       string
	searchSpecsLimit      int
	searchExamplesQuery   string
	searchRunbooksQuery   string
	searchEIPsQuery       string
	searchSpecsQuery      string
)

var searchCmd = &cobra.Command{
	GroupID: groupWorkflow,
	Use:     "search [query]",
	Short:   "Search all indices; use 'search examples' for query patterns",
	Long: `Semantic search over query examples, investigation runbooks, EIPs, and consensus specs.

For data queries, start with 'panda search examples "<topic>"' to get SQL/API
patterns without unrelated protocol results. When called with a query and no
subcommand, this command searches all indices at once and prints compact
summaries for non-example results.

Operations, the calls panda runs, are searched the same way an agent searches
them over MCP: 'panda search operations "<topic>"'.

Examples:
  panda search examples "attestation participation"
  panda search operations "validator balance"
  panda search runbooks "finality delay"
  panda search "eip-4844"
  panda search eips "account abstraction"
  panda search consensus-specs "MAX_EFFECTIVE_BALANCE"`,
	Args: cobra.ArbitraryArgs,
	RunE: runSearchAll,
}

var searchExamplesCmd = &cobra.Command{
	Use:   "examples <query...>",
	Short: "Search query examples",
	Args:  queryArgsOrFlag(&searchExamplesQuery),
	RunE:  runSearchExamples,
}

var searchRunbooksCmd = &cobra.Command{
	Use:   "runbooks <query...>",
	Short: "Search investigation runbooks",
	Args:  queryArgsOrFlag(&searchRunbooksQuery),
	RunE:  runSearchRunbooks,
}

var searchEIPsCmd = &cobra.Command{
	Use:   "eips <query...>",
	Short: "Search Ethereum Improvement Proposals",
	Args:  queryArgsOrFlag(&searchEIPsQuery),
	RunE:  runSearchEIPs,
}

var searchOperationsCmd = &cobra.Command{
	Use:   "operations [query...]",
	Short: "Search operations, as the MCP search tool does; name operation ids for their arguments",
	Long: `Search the operations panda runs, the same list an agent searches with the
MCP search tool. Name one or more operation ids to get their arguments, and
leave the query empty to list every operation.

Each operation shows the command that runs it and the MCP call an agent makes.

Examples:
  panda search operations "validator balance"
  panda search operations dora.get_validator
  panda search operations`,
	Args: cobra.ArbitraryArgs,
	RunE: runSearchOperations,
}

var searchSpecsCmd = &cobra.Command{
	Use:     "consensus-specs <query...>",
	Aliases: []string{"specs"},
	Short:   "Search consensus-specs documents and protocol constants",
	Args:    queryArgsOrFlag(&searchSpecsQuery),
	RunE:    runSearchSpecs,
}

func init() {
	rootCmd.AddCommand(searchCmd)
	searchCmd.AddCommand(searchExamplesCmd)
	searchCmd.AddCommand(searchRunbooksCmd)
	searchCmd.AddCommand(searchEIPsCmd)
	searchCmd.AddCommand(searchSpecsCmd)
	searchCmd.AddCommand(searchOperationsCmd)

	searchOperationsCmd.ValidArgsFunction = noCompletions

	searchCmd.Flags().IntVar(&searchAllLimit, "limit", 3, "Max results per index (default: 3)")
	searchCmd.ValidArgsFunction = noCompletions

	searchExamplesCmd.Flags().StringVar(&searchExamplesQuery, "query", "", "Query text (alternative to positional query)")
	searchExamplesCmd.Flags().StringVar(&searchExampleCategory, "category", "", "Filter by category")
	searchExamplesCmd.Flags().StringVar(&searchExampleDataset, "dataset", "", "Filter by dataset (names: panda datasets)")
	searchExamplesCmd.Flags().IntVar(&searchExampleLimit, "limit", 3, "Max results (default: 3, max: 10)")
	searchExamplesCmd.ValidArgsFunction = noCompletions

	searchRunbooksCmd.Flags().StringVar(&searchRunbooksQuery, "query", "", "Query text (alternative to positional query)")
	searchRunbooksCmd.Flags().StringVar(&searchRunbookTag, "tag", "", "Filter by tag")
	searchRunbooksCmd.Flags().IntVar(&searchRunbookLimit, "limit", 3, "Max results (default: 3, max: 5)")
	searchRunbooksCmd.ValidArgsFunction = noCompletions

	searchEIPsCmd.Flags().StringVar(&searchEIPsQuery, "query", "", "Query text (alternative to positional query)")
	searchEIPsCmd.Flags().StringVar(&searchEIPStatus, "status", "", "Filter by status (e.g., Final, Draft)")
	searchEIPsCmd.Flags().StringVar(&searchEIPCategory, "category", "", "Filter by category (e.g., Core, ERC)")
	searchEIPsCmd.Flags().StringVar(&searchEIPType, "type", "", "Filter by type (e.g., Standards Track)")
	searchEIPsCmd.Flags().IntVar(&searchEIPLimit, "limit", 5, "Max results (default: 5, max: 10)")
	searchEIPsCmd.ValidArgsFunction = noCompletions

	searchSpecsCmd.Flags().StringVar(&searchSpecsQuery, "query", "", "Query text (alternative to positional query)")
	searchSpecsCmd.Flags().StringVar(&searchSpecsFork, "fork", "", "Filter by consensus fork (e.g., deneb, electra)")
	searchSpecsCmd.Flags().IntVar(&searchSpecsLimit, "limit", 5, "Max results (default: 5, max: 10)")
	searchSpecsCmd.ValidArgsFunction = noCompletions
}

func queryArgsOrFlag(queryFlag *string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if strings.TrimSpace(*queryFlag) != "" {
			return nil
		}

		if len(args) == 0 {
			return fmt.Errorf("requires a query; pass positional words or --query")
		}

		return nil
	}
}

func queryFromArgsOrFlag(args []string, queryFlag string) string {
	if strings.TrimSpace(queryFlag) != "" {
		return queryFlag
	}

	return strings.Join(args, " ")
}

func runSearchAll(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return cmd.Help()
	}

	query := strings.Join(args, " ")
	ctx := cmd.Context()

	var (
		examplesResp *serverapi.SearchExamplesResponse
		runbooksResp *serverapi.SearchRunbooksResponse
		eipsResp     *serverapi.SearchEIPsResponse
		specsResp    *serverapi.SearchSpecsResponse
		opsResp      *serverapi.SearchOperationsResponse
		examplesErr  error
		runbooksErr  error
		eipsErr      error
		specsErr     error
		opsErr       error
	)

	var wg sync.WaitGroup

	wg.Add(5)

	go func() {
		defer wg.Done()
		opsResp, opsErr = searchOperations(ctx, query)
	}()

	go func() {
		defer wg.Done()
		examplesResp, examplesErr = searchExamples(ctx, query, "", "", searchAllLimit)
	}()

	go func() {
		defer wg.Done()
		runbooksResp, runbooksErr = searchRunbooks(ctx, query, "", searchAllLimit)
	}()

	go func() {
		defer wg.Done()
		eipsResp, eipsErr = searchEIPs(ctx, query, "", "", "", searchAllLimit)
	}()

	go func() {
		defer wg.Done()
		specsResp, specsErr = searchSpecs(ctx, query, "", searchAllLimit)
	}()

	wg.Wait()

	if isJSON() {
		if examplesErr != nil {
			return fmt.Errorf("searching examples: %w", examplesErr)
		}

		if runbooksErr != nil {
			return fmt.Errorf("searching runbooks: %w", runbooksErr)
		}

		if eipsErr != nil {
			return fmt.Errorf("searching eips: %w", eipsErr)
		}

		if specsErr != nil {
			return fmt.Errorf("searching specs: %w", specsErr)
		}

		if opsErr != nil {
			return fmt.Errorf("searching operations: %w", opsErr)
		}

		return printJSON(map[string]any{
			"query":      query,
			"operations": opsResp.Operations[:min(len(opsResp.Operations), searchAllLimit)],
			"examples":   examplesResp,
			"runbooks":   compactRunbookResponse(runbooksResp),
			"eips":       eipsResp,
			"specs":      specsResp,
		})
	}

	sections := 0

	if opsErr == nil && len(opsResp.Operations) > 0 {
		sections++
		fmt.Printf("=== Operations (%d) ===\n\n", len(opsResp.Operations))
		printOperationResults(opsResp.Operations[:min(len(opsResp.Operations), searchAllLimit)])
	}

	if examplesErr == nil && len(examplesResp.Results) > 0 {
		if sections > 0 {
			fmt.Println()
		}

		sections++
		fmt.Printf("=== Examples (%d) ===\n\n", examplesResp.TotalMatches)
		printExampleResults(examplesResp.Results)
	}

	if runbooksErr == nil && len(runbooksResp.Results) > 0 {
		if sections > 0 {
			fmt.Println()
		}

		sections++
		fmt.Printf("=== Runbooks (%d) ===\n\n", runbooksResp.TotalMatches)
		printRunbookSummaries(runbooksResp.Results)
	}

	if eipsErr == nil && len(eipsResp.Results) > 0 {
		if sections > 0 {
			fmt.Println()
		}

		sections++
		fmt.Printf("=== EIPs (%d) ===\n\n", eipsResp.TotalMatches)
		printEIPResults(eipsResp.Results)
	}

	if specsErr == nil && specsResp != nil {
		specMatches := len(specsResp.Specs) + len(specsResp.Constants)
		if specMatches > 0 {
			if sections > 0 {
				fmt.Println()
			}

			sections++
			fmt.Printf("=== Consensus Specs (%d) ===\n\n", specMatches)
			printSpecResults(specsResp)
		}
	}

	if sections == 0 {
		fmt.Println("No results found.")
	}

	var errs []string
	if examplesErr != nil {
		errs = append(errs, fmt.Sprintf("examples: %v", examplesErr))
	}

	if runbooksErr != nil {
		errs = append(errs, fmt.Sprintf("runbooks: %v", runbooksErr))
	}

	if eipsErr != nil {
		errs = append(errs, fmt.Sprintf("eips: %v", eipsErr))
	}

	if specsErr != nil {
		errs = append(errs, fmt.Sprintf("specs: %v", specsErr))
	}

	if opsErr != nil {
		errs = append(errs, fmt.Sprintf("operations: %v", opsErr))
	}

	if len(errs) > 0 {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "\nWarning: some searches failed: %s\n",
			strings.Join(errs, "; "))
	}

	return nil
}

func runSearchOperations(cmd *cobra.Command, args []string) error {
	response, err := searchOperations(commandContext(cmd), strings.Join(args, " "))
	if err != nil {
		return err
	}

	if isJSON() {
		return printJSON(response)
	}

	if len(response.Operations) == 0 {
		fmt.Println("No matching operations found.")

		return nil
	}

	printOperationResults(response.Operations)

	return nil
}

func printOperationResults(ops []serverapi.SearchOperation) {
	for i, op := range ops {
		if i > 0 {
			fmt.Println("---")
		}

		fmt.Printf("%s (%s)\n  %s\n", op.ID, op.Tool, op.Summary)

		for _, arg := range op.Args {
			required := ""
			if arg.Required {
				required = ", required"
			}

			fmt.Printf("    %s (%s%s): %s\n", arg.Name, arg.Type, required, arg.Description)
		}

		def, known := knownOperation(op.ID)
		if !known {
			def = operations.Definition{ID: op.ID, Effect: operations.Read}
			if op.Tool == "trigger" {
				def.Effect = operations.Trigger
			}
		}

		fmt.Printf("  CLI: %s\n", operationUsage(def, op.Args))
		fmt.Printf("  MCP: %s {\"operation\": %q, \"args\": {...}}\n", op.Tool, op.ID)
	}

	fmt.Println()
	fmt.Println("Arguments of an operation: panda search operations <id>")
}

func runSearchExamples(cmd *cobra.Command, args []string) error {
	query := queryFromArgsOrFlag(args, searchExamplesQuery)
	response, err := searchExamples(cmd.Context(), query, searchExampleCategory, searchExampleDataset, searchExampleLimit)
	if err != nil {
		return err
	}

	if isJSON() {
		return printJSON(response)
	}

	if len(response.Results) == 0 {
		fmt.Println("No matching examples found.")
		return nil
	}

	printExampleResults(response.Results)
	printExampleUsageHints(query, response.Results)

	return nil
}

func runSearchRunbooks(cmd *cobra.Command, args []string) error {
	query := queryFromArgsOrFlag(args, searchRunbooksQuery)
	response, err := searchRunbooks(cmd.Context(), query, searchRunbookTag, searchRunbookLimit)
	if err != nil {
		return err
	}

	if isJSON() {
		return printJSON(response)
	}

	if len(response.Results) == 0 {
		fmt.Println("No matching runbooks found.")
		return nil
	}

	printRunbookResults(response.Results)

	return nil
}

func runSearchEIPs(cmd *cobra.Command, args []string) error {
	query := queryFromArgsOrFlag(args, searchEIPsQuery)
	response, err := searchEIPs(
		cmd.Context(), query,
		searchEIPStatus, searchEIPCategory, searchEIPType,
		searchEIPLimit,
	)
	if err != nil {
		return err
	}

	if isJSON() {
		return printJSON(response)
	}

	if len(response.Results) == 0 {
		fmt.Println("No matching EIPs found.")
		return nil
	}

	printEIPResults(response.Results)

	return nil
}

func printExampleResults(results []*serverapi.SearchExampleResult) {
	for i, result := range results {
		if i > 0 {
			fmt.Println("---")
		}

		fmt.Printf("[%s] %s (score: %.2f)\n",
			result.CategoryName, result.ExampleName, result.SimilarityScore)
		fmt.Printf("  %s\n", result.Description)

		if result.Target != "" {
			fmt.Printf("  Target: %s\n", result.Target)
		}

		if result.Dataset != "" {
			fmt.Printf("  Dataset: %s\n", result.Dataset)
		}

		fmt.Printf("\n%s\n\n", result.Query)
	}
}

func printExampleUsageHints(_ string, results []*serverapi.SearchExampleResult) {
	if len(results) == 0 {
		return
	}

	var hasDataset, hasSQL bool
	targets := make(map[string]struct{})
	for _, result := range results {
		if result == nil {
			continue
		}

		hasDataset = hasDataset || result.Dataset != ""
		hasSQL = hasSQL || looksLikeSQLExample(result.Query)
		if result.Target != "" {
			targets[result.Target] = struct{}{}
		}
	}

	fmt.Println("Tips:")
	fmt.Println("  Search examples are reusable patterns; replace placeholders and concrete network/time filters before executing.")
	if hasSQL {
		fmt.Println("  For SQL examples, Target is the ClickHouse datasource/cluster: panda clickhouse query-raw <Target> \"<SQL>\"")
	}
	if len(targets) > 1 {
		fmt.Println("  Results span multiple Targets; query each Target separately and combine the bounded results client-side.")
	}
	if hasDataset {
		fmt.Println("  Dataset is a guide name, not a datasource or database. Read it for syntax/placement: panda datasets <Dataset>")
	}
}

func looksLikeSQLExample(query string) bool {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return false
	}

	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{"select ", "with ", "show ", "describe ", "explain "} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}

	return false
}

func printRunbookResults(results []*serverapi.SearchRunbookResult) {
	for i, result := range results {
		if i > 0 {
			fmt.Print("\n---\n\n")
		}

		fmt.Printf("%s (score: %.2f)\n", result.Name, result.SimilarityScore)
		fmt.Printf("  %s\n", result.Description)
		fmt.Printf("  Tags: %s\n", strings.Join(result.Tags, ", "))

		if len(result.Prerequisites) > 0 {
			fmt.Printf("  Prerequisites: %s\n",
				strings.Join(result.Prerequisites, ", "))
		}

		fmt.Printf("  Read full content: panda read %s\n", result.Ref)
	}
}

func compactRunbookResponse(resp *serverapi.SearchRunbooksResponse) *serverapi.SearchRunbooksResponse {
	return resp
}

func printRunbookSummaries(results []*serverapi.SearchRunbookResult) {
	for i, result := range results {
		if i > 0 {
			fmt.Print("\n---\n\n")
		}

		fmt.Printf("%s (score: %.2f)\n", result.Name, result.SimilarityScore)
		fmt.Printf("  %s\n", result.Description)
		fmt.Printf("  Tags: %s\n", strings.Join(result.Tags, ", "))

		if len(result.Prerequisites) > 0 {
			fmt.Printf("  Prerequisites: %s\n",
				strings.Join(result.Prerequisites, ", "))
		}

		fmt.Printf("  Read full content: panda read %s\n", result.Ref)
	}
}

func printEIPResults(results []*serverapi.SearchEIPResult) {
	for i, result := range results {
		if i > 0 {
			fmt.Println("---")
		}

		fmt.Printf("EIP-%d: %s (score: %.2f)\n",
			result.Number, result.Title, result.SimilarityScore)

		if result.Description != "" {
			fmt.Printf("  %s\n", result.Description)
		}

		fmt.Printf("  Status: %s | Type: %s", result.Status, result.Type)
		if result.Category != "" {
			fmt.Printf(" | Category: %s", result.Category)
		}

		fmt.Println()
		fmt.Printf("  Read full content: panda read %s\n", result.Ref)
		fmt.Printf("  %s\n", result.URL)
	}
}

func runSearchSpecs(cmd *cobra.Command, args []string) error {
	query := queryFromArgsOrFlag(args, searchSpecsQuery)
	response, err := searchSpecs(cmd.Context(), query, searchSpecsFork, searchSpecsLimit)
	if err != nil {
		return err
	}

	if isJSON() {
		return printJSON(response)
	}

	if len(response.Specs) == 0 && len(response.Constants) == 0 {
		fmt.Println("No matching consensus specs found.")
		return nil
	}

	printSpecResults(response)

	return nil
}

func printSpecResults(response *serverapi.SearchSpecsResponse) {
	if len(response.Constants) > 0 {
		fmt.Println("Constants:")

		for _, c := range response.Constants {
			fmt.Printf("  %s = %s (fork: %s, score: %.2f)\n",
				c.Name, c.Value, c.Fork, c.SimilarityScore)
		}

		if len(response.Specs) > 0 {
			fmt.Println()
		}
	}

	for i, result := range response.Specs {
		if i > 0 {
			fmt.Println("---")
		}

		fmt.Printf("[%s] %s (score: %.2f)\n", result.Fork, result.Title, result.SimilarityScore)
		fmt.Printf("  Topic: %s\n", result.Topic)
		fmt.Printf("  Read full content: panda read %s\n", result.Ref)
		fmt.Printf("  %s\n", result.URL)
	}
}

type hostedSearchResult struct {
	Operations []serverapi.SearchOperation       `json:"operations"`
	Examples   *serverapi.SearchExamplesResponse `json:"examples"`
	Runbooks   *serverapi.SearchRunbooksResponse `json:"runbooks"`
	EIPs       *serverapi.SearchEIPsResponse     `json:"eips"`
	Specs      *serverapi.SearchSpecsResponse    `json:"specs"`
	Note       string                            `json:"note"`
}

func searchServer[T any](
	ctx context.Context,
	target serverTarget,
	v1Path, kind, queryText string,
	filters url.Values,
	pick func(hostedSearchResult) *T,
) (*T, error) {
	if !target.hosted {
		filters.Set("query", queryText)

		var response T
		if err := serverGetJSON(ctx, v1Path, filters, &response); err != nil {
			return nil, err
		}

		return &response, nil
	}

	filters.Set("q", queryText)

	if kind != "" {
		filters.Set("type", kind)
	}

	var found hostedSearchResult
	if err := serverGetJSON(ctx, "/api/v2/search", filters, &found); err != nil {
		return nil, err
	}

	if response := pick(found); response != nil {
		return response, nil
	}

	if found.Note != "" {
		return nil, fmt.Errorf("hosted panda did not search %s: %s", kind, found.Note)
	}

	return nil, fmt.Errorf("hosted panda did not search %s for %q", kind, queryText)
}

func limitFilter(limit int) url.Values {
	filters := url.Values{}
	if limit > 0 {
		filters.Set("limit", strconv.Itoa(limit))
	}

	return filters
}

func searchOperations(ctx context.Context, queryText string) (*serverapi.SearchOperationsResponse, error) {
	target, err := loadServerTarget()
	if err != nil {
		return nil, err
	}

	return searchServer(ctx, target, "/api/v1/search/operations", "", queryText, url.Values{},
		func(found hostedSearchResult) *serverapi.SearchOperationsResponse {
			return &serverapi.SearchOperationsResponse{Query: queryText, Operations: found.Operations}
		})
}

func searchExamples(ctx context.Context, queryText, category, dataset string, limit int) (*serverapi.SearchExamplesResponse, error) {
	target, err := loadServerTarget()
	if err != nil {
		return nil, err
	}

	filters := limitFilter(limit)
	if category != "" {
		filters.Set("category", category)
	}

	if dataset != "" {
		filters.Set("dataset", dataset)
	}

	return searchServer(ctx, target, "/api/v1/search/examples", "examples", queryText, filters,
		func(found hostedSearchResult) *serverapi.SearchExamplesResponse { return found.Examples })
}

func searchRunbooks(ctx context.Context, queryText, tag string, limit int) (*serverapi.SearchRunbooksResponse, error) {
	target, err := loadServerTarget()
	if err != nil {
		return nil, err
	}

	filters := limitFilter(limit)
	if tag != "" {
		filters.Set("tag", tag)
	}

	return searchServer(ctx, target, "/api/v1/search/runbooks", "runbooks", queryText, filters,
		func(found hostedSearchResult) *serverapi.SearchRunbooksResponse { return found.Runbooks })
}

func searchEIPs(
	ctx context.Context,
	queryText, status, category, eipType string,
	limit int,
) (*serverapi.SearchEIPsResponse, error) {
	target, err := loadServerTarget()
	if err != nil {
		return nil, err
	}

	if target.hosted && (category != "" || eipType != "") {
		return nil, fmt.Errorf("hosted panda filters EIPs by --status only, not by --category or --type")
	}

	filters := limitFilter(limit)
	if status != "" {
		filters.Set("status", status)
	}

	if category != "" {
		filters.Set("category", category)
	}

	if eipType != "" {
		filters.Set("type", eipType)
	}

	return searchServer(ctx, target, "/api/v1/search/eips", "eips", queryText, filters,
		func(found hostedSearchResult) *serverapi.SearchEIPsResponse { return found.EIPs })
}

func searchSpecs(
	ctx context.Context,
	queryText, fork string,
	limit int,
) (*serverapi.SearchSpecsResponse, error) {
	target, err := loadServerTarget()
	if err != nil {
		return nil, err
	}

	filters := limitFilter(limit)
	if fork != "" {
		filters.Set("fork", fork)
	}

	return searchServer(ctx, target, "/api/v1/search/consensus-specs", "consensus-specs", queryText, filters,
		func(found hostedSearchResult) *serverapi.SearchSpecsResponse { return found.Specs })
}
