package server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

const benchmarkoorAPIPrefix = "/benchmarkoor/api/v1"

var benchmarkoorFilterKey = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

var benchmarkoorReservedParams = map[string]struct{}{
	"limit":  {},
	"offset": {},
	"select": {},
	"order":  {},
}

func (s *service) benchmarkoorBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.BenchmarkoorGetIndex, func(ctx context.Context, args operations.BenchmarkoorDatasourceArgs) (operations.Media, error) {
			return s.benchmarkoorGet(ctx, args.Datasource, "/index/", nil)
		}),
		operations.Bind(operations.BenchmarkoorListRuns, func(ctx context.Context, args operations.BenchmarkoorListRunsArgs) (operations.Media, error) {
			return s.benchmarkoorQuery(ctx, args.Datasource, "/index/query/runs", benchmarkoorQueryArgs{
				args.Limit, args.Offset, args.Select, args.Order, args.Filters,
			}, "run_id", args.RunID, "client", args.Client, "status", args.Status, "suite_hash", args.SuiteHash)
		}),
		operations.Bind(operations.BenchmarkoorGetRun, func(ctx context.Context, args operations.BenchmarkoorRunArgs) (operations.Media, error) {
			return s.benchmarkoorGet(ctx, args.Datasource, "/index/query/runs", url.Values{"run_id": {"eq." + args.RunID}, "limit": {"1"}})
		}),
		operations.Bind(operations.BenchmarkoorListSuites, func(ctx context.Context, args operations.BenchmarkoorListSuitesArgs) (operations.Media, error) {
			return s.benchmarkoorQuery(ctx, args.Datasource, "/index/query/suites", benchmarkoorQueryArgs{
				args.Limit, args.Offset, args.Select, args.Order, args.Filters,
			}, "suite_hash", args.SuiteHash)
		}),
		operations.Bind(operations.BenchmarkoorGetSuiteStats, func(ctx context.Context, args operations.BenchmarkoorSuiteStatsArgs) (operations.Media, error) {
			params := url.Values{}
			if args.MaxRunsPerClient > 0 {
				params.Set("max_runs_per_client", strconv.FormatUint(args.MaxRunsPerClient, 10))
			}

			return s.benchmarkoorGet(ctx, args.Datasource, "/index/suites/"+url.PathEscape(args.SuiteHash)+"/stats", params)
		}),
		operations.Bind(operations.BenchmarkoorQueryTestStats, func(ctx context.Context, args operations.BenchmarkoorTestStatsArgs) (operations.Media, error) {
			return s.benchmarkoorTestStats(ctx, "/index/query/test_stats", args)
		}),
		operations.Bind(operations.BenchmarkoorQueryBlockLogs, func(ctx context.Context, args operations.BenchmarkoorTestStatsArgs) (operations.Media, error) {
			return s.benchmarkoorTestStats(ctx, "/index/query/test_stats_block_logs", args)
		}),
		operations.Bind(operations.BenchmarkoorListLiveRuns, func(ctx context.Context, args operations.BenchmarkoorDatasourceArgs) (operations.Media, error) {
			return s.benchmarkoorGet(ctx, args.Datasource, "/index/live_runs", nil)
		}),
		operations.Bind(operations.BenchmarkoorGetFile, s.benchmarkoorGetFile),
		operations.Bind(operations.BenchmarkoorLinkRun, func(ctx context.Context, args operations.BenchmarkoorRunArgs) (operations.BenchmarkoorLink, error) {
			return s.benchmarkoorLink(ctx, args.Datasource, "/runs/"+url.PathEscape(args.RunID))
		}),
		operations.Bind(operations.BenchmarkoorLinkSuite, func(ctx context.Context, args operations.BenchmarkoorSuiteArgs) (operations.BenchmarkoorLink, error) {
			return s.benchmarkoorLink(ctx, args.Datasource, "/suites/"+url.PathEscape(args.SuiteHash))
		}),
	}
}

type benchmarkoorQueryArgs struct {
	limit, offset uint64
	sel, order    string
	filters       map[string]string
}

func (s *service) benchmarkoorTestStats(ctx context.Context, apiPath string, args operations.BenchmarkoorTestStatsArgs) (operations.Media, error) {
	return s.benchmarkoorQuery(ctx, args.Datasource, apiPath, benchmarkoorQueryArgs{
		args.Limit, args.Offset, args.Select, args.Order, args.Filters,
	}, "run_id", args.RunID, "client", args.Client, "test_name", args.TestName, "suite_hash", args.SuiteHash)
}

func (s *service) benchmarkoorQuery(ctx context.Context, datasource, apiPath string, query benchmarkoorQueryArgs, eq ...string) (operations.Media, error) {
	params, err := benchmarkoorQueryParams(query, eq)
	if err != nil {
		return operations.Media{}, err
	}

	return s.benchmarkoorGet(ctx, datasource, apiPath, params)
}

func benchmarkoorQueryParams(query benchmarkoorQueryArgs, eq []string) (url.Values, error) {
	params := url.Values{}

	if query.limit > 0 {
		params.Set("limit", strconv.FormatUint(query.limit, 10))
	}

	if query.offset > 0 {
		params.Set("offset", strconv.FormatUint(query.offset, 10))
	}

	if query.sel != "" {
		params.Set("select", query.sel)
	}

	if query.order != "" {
		params.Set("order", query.order)
	}

	for i := 0; i+1 < len(eq); i += 2 {
		if eq[i+1] != "" {
			params.Set(eq[i], "eq."+eq[i+1])
		}
	}

	for column, value := range query.filters {
		if !benchmarkoorFilterKey.MatchString(column) {
			return nil, operations.NewError(http.StatusBadRequest, fmt.Sprintf("invalid filter column %q", column))
		}

		if _, reserved := benchmarkoorReservedParams[column]; reserved {
			return nil, operations.NewError(http.StatusBadRequest, fmt.Sprintf("filter column %q collides with a reserved parameter; use the %s argument", column, column))
		}

		if value == "" {
			return nil, operations.NewError(http.StatusBadRequest, fmt.Sprintf("filter %q must be an 'operator.value' string (e.g. \"eq.geth\")", column))
		}

		params.Set(column, value)
	}

	return params, nil
}

func (s *service) benchmarkoorGetFile(ctx context.Context, args operations.BenchmarkoorFileArgs) (operations.Media, error) {
	filePath := strings.TrimPrefix(args.Path, "/")
	if filePath == "" || strings.Contains(filePath, "..") {
		return operations.Media{}, operations.NewError(http.StatusBadRequest, "path must be a relative storage path without '..'")
	}

	segments := strings.Split(filePath, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}

	return s.benchmarkoorGet(ctx, args.Datasource, "/files/"+strings.Join(segments, "/"), nil)
}

func (s *service) benchmarkoorLink(ctx context.Context, name, uiPath string) (operations.BenchmarkoorLink, error) {
	datasource, err := s.benchmarkoorDatasource(ctx, name)
	if err != nil {
		return operations.BenchmarkoorLink{}, err
	}

	if _, status, err := s.proxyServiceForDatasource(ctx, "benchmarkoor", datasource); err != nil {
		return operations.BenchmarkoorLink{}, operations.NewError(status, err.Error())
	}

	info, ok := s.benchmarkoorDatasourceInfo(ctx, datasource)
	if !ok {
		return operations.BenchmarkoorLink{}, operations.NewError(http.StatusNotFound, fmt.Sprintf("benchmarkoor datasource %q not found", datasource))
	}

	uiURL := strings.TrimRight(info.Metadata["ui_url"], "/")
	if uiURL == "" {
		return operations.BenchmarkoorLink{}, operations.NewError(http.StatusNotFound, fmt.Sprintf("benchmarkoor datasource %q has no ui_url configured", datasource))
	}

	return operations.BenchmarkoorLink{URL: uiURL + uiPath, Datasource: datasource}, nil
}

func (s *service) benchmarkoorGet(ctx context.Context, name, apiPath string, params url.Values) (operations.Media, error) {
	datasource, err := s.benchmarkoorDatasource(ctx, name)
	if err != nil {
		return operations.Media{}, err
	}

	return s.datasourceGet(ctx, "benchmarkoor", datasource, benchmarkoorAPIPrefix+apiPath, params)
}

func (s *service) benchmarkoorDatasources(ctx context.Context) ([]benchmarkoorInfo, error) {
	view, err := s.view(ctx)
	if err != nil {
		return nil, err
	}

	infos := view.ofType("benchmarkoor")

	result := make([]benchmarkoorInfo, 0, len(infos))
	for _, info := range infos {
		result = append(result, benchmarkoorInfo{
			Name:        info.Name,
			Description: info.Description,
			Metadata:    info.Metadata,
		})
	}

	return result, nil
}

type benchmarkoorInfo struct {
	Name        string
	Description string
	Metadata    map[string]string
}

func (s *service) benchmarkoorDatasourceInfo(ctx context.Context, name string) (benchmarkoorInfo, bool) {
	infos, err := s.benchmarkoorDatasources(ctx)
	if err != nil {
		return benchmarkoorInfo{}, false
	}

	for _, info := range infos {
		if info.Name == name {
			return info, true
		}
	}

	return benchmarkoorInfo{}, false
}

func (s *service) benchmarkoorDatasource(ctx context.Context, datasource string) (string, error) {
	infos, err := s.benchmarkoorDatasources(ctx)
	if err != nil {
		return "", operations.NewError(http.StatusServiceUnavailable, err.Error())
	}

	names := make([]string, 0, len(infos))
	for _, info := range infos {
		names = append(names, info.Name)
	}

	sort.Strings(names)

	if datasource != "" {
		for _, name := range names {
			if name == datasource {
				return datasource, nil
			}
		}

		return "", operations.NewError(http.StatusNotFound, fmt.Sprintf("unknown benchmarkoor datasource %q. Available: %v", datasource, names))
	}

	switch len(names) {
	case 0:
		return "", operations.NewError(http.StatusServiceUnavailable, "no benchmarkoor datasources are available")
	case 1:
		return names[0], nil
	default:
		return "", operations.NewError(http.StatusBadRequest, fmt.Sprintf("datasource is required when multiple benchmarkoor datasources exist. Available: %v", names))
	}
}
