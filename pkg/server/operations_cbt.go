package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	cbtmodule "github.com/ethpandaops/panda/modules/cbt"
	"github.com/ethpandaops/panda/pkg/operations"
)

const cbtMaxResponseSize = 16 * 1024 * 1024

func (s *service) cbtBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.CBTListNetworks, s.cbtListNetworks),
		operations.Bind(operations.CBTListModels, func(ctx context.Context, args operations.CBTListModelsArgs) (operations.CBTModels, error) {
			return cbtGet[operations.CBTModels](ctx, s, args.Network, "/api/v1/models",
				cbtQuery("type", args.Type, "database", args.Database, "search", args.Search))
		}),
		operations.Bind(operations.CBTListExternalModels, func(ctx context.Context, args operations.CBTListExternalModelsArgs) (operations.CBTExternalModels, error) {
			return cbtGet[operations.CBTExternalModels](ctx, s, args.Network, "/api/v1/models/external", cbtQuery("database", args.Database))
		}),
		operations.Bind(operations.CBTGetExternalModel, func(ctx context.Context, args operations.CBTModelArgs) (operations.CBTExternalModel, error) {
			return cbtGet[operations.CBTExternalModel](ctx, s, args.Network, "/api/v1/models/external/"+url.PathEscape(args.ID), nil)
		}),
		operations.Bind(operations.CBTGetExternalBounds, s.cbtExternalBounds),
		operations.Bind(operations.CBTListTransformations, func(ctx context.Context, args operations.CBTListTransformationsArgs) (operations.CBTTransformations, error) {
			return cbtGet[operations.CBTTransformations](ctx, s, args.Network, "/api/v1/models/transformations",
				cbtQuery("database", args.Database, "type", args.Type, "status", args.Status))
		}),
		operations.Bind(operations.CBTGetTransformation, func(ctx context.Context, args operations.CBTModelArgs) (operations.CBTTransformation, error) {
			return cbtGet[operations.CBTTransformation](ctx, s, args.Network, "/api/v1/models/transformations/"+url.PathEscape(args.ID), nil)
		}),
		operations.Bind(operations.CBTGetTransformationCoverage, s.cbtTransformationCoverage),
		operations.Bind(operations.CBTDebugCoverage, func(ctx context.Context, args operations.CBTDebugCoverageArgs) (operations.CBTCoverageDebug, error) {
			path := fmt.Sprintf("/api/v1/models/transformations/%s/coverage/%d", url.PathEscape(args.ID), args.Position)

			return cbtGet[operations.CBTCoverageDebug](ctx, s, args.Network, path, nil)
		}),
		operations.Bind(operations.CBTGetScheduledRuns, s.cbtScheduledRuns),
		operations.Bind(operations.CBTGetIntervalTypes, func(ctx context.Context, args operations.CBTNetworkArgs) (operations.CBTIntervalTypes, error) {
			return cbtGet[operations.CBTIntervalTypes](ctx, s, args.Network, "/api/v1/interval/types", nil)
		}),
		operations.Bind(operations.CBTLinkModel, s.cbtLinkModel),
	}
}

func (s *service) cbtListNetworks(context.Context, operations.CBTListNetworksArgs) (operations.CBTNetworks, error) {
	networks, err := s.cbtNetworks()
	if err != nil {
		return operations.CBTNetworks{}, operations.NewError(http.StatusServiceUnavailable, err.Error())
	}

	result := operations.CBTNetworks{Networks: make([]operations.CBTNetwork, 0, len(networks))}
	for _, name := range slices.Sorted(maps.Keys(networks)) {
		result.Networks = append(result.Networks, operations.CBTNetwork{Name: name, URL: networks[name]})
	}

	return result, nil
}

func (s *service) cbtExternalBounds(ctx context.Context, args operations.CBTExternalBoundsArgs) (operations.CBTExternalBoundsList, error) {
	if args.ID == "" {
		return cbtGet[operations.CBTExternalBoundsList](ctx, s, args.Network, "/api/v1/models/external/bounds", nil)
	}

	bounds, err := cbtGet[operations.CBTExternalBounds](ctx, s, args.Network, "/api/v1/models/external/"+url.PathEscape(args.ID)+"/bounds", nil)
	if err != nil {
		return operations.CBTExternalBoundsList{}, err
	}

	return operations.CBTExternalBoundsList{Bounds: []operations.CBTExternalBounds{bounds}, Total: 1}, nil
}

func (s *service) cbtTransformationCoverage(ctx context.Context, args operations.CBTTransformationsArgs) (operations.CBTCoverageList, error) {
	if args.ID == "" {
		return cbtGet[operations.CBTCoverageList](ctx, s, args.Network, "/api/v1/models/transformations/coverage", cbtQuery("database", args.Database))
	}

	coverage, err := cbtGet[operations.CBTCoverage](ctx, s, args.Network, "/api/v1/models/transformations/"+url.PathEscape(args.ID)+"/coverage", nil)
	if err != nil {
		return operations.CBTCoverageList{}, err
	}

	return operations.CBTCoverageList{Coverage: []operations.CBTCoverage{coverage}, Total: 1}, nil
}

func (s *service) cbtScheduledRuns(ctx context.Context, args operations.CBTTransformationsArgs) (operations.CBTScheduledRuns, error) {
	if args.ID == "" {
		return cbtGet[operations.CBTScheduledRuns](ctx, s, args.Network, "/api/v1/models/transformations/runs", cbtQuery("database", args.Database))
	}

	run, err := cbtGet[operations.CBTScheduledRun](ctx, s, args.Network, "/api/v1/models/transformations/"+url.PathEscape(args.ID)+"/runs", nil)
	if err != nil {
		return operations.CBTScheduledRuns{}, err
	}

	return operations.CBTScheduledRuns{Runs: []operations.CBTScheduledRun{run}, Total: 1}, nil
}

func (s *service) cbtLinkModel(_ context.Context, args operations.CBTModelArgs) (operations.CBTLink, error) {
	baseURL, err := s.cbtBaseURL(args.Network)
	if err != nil {
		return operations.CBTLink{}, err
	}

	linkPath := "/models/" + url.PathEscape(args.ID)
	if database, table, ok := strings.Cut(args.ID, "."); ok {
		linkPath = "/models/" + url.PathEscape(database) + "/" + url.PathEscape(table)
	}

	return operations.CBTLink{URL: strings.TrimRight(baseURL, "/") + linkPath}, nil
}

func cbtQuery(pairs ...string) url.Values {
	params := url.Values{}

	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			params.Set(pairs[i], pairs[i+1])
		}
	}

	return params
}

func (s *service) cbtNetworks() (map[string]string, error) {
	if s.cartographoorClient == nil {
		return nil, fmt.Errorf("cbt is unavailable")
	}

	networks := make(map[string]string)
	for name := range s.cartographoorClient.GetActiveNetworks() {
		networks[name] = cbtmodule.NetworkBaseURL(name)
	}

	return networks, nil
}

func (s *service) cbtBaseURL(network string) (string, error) {
	networks, err := s.cbtNetworks()
	if err != nil {
		return "", operations.NewError(http.StatusServiceUnavailable, err.Error())
	}

	baseURL, ok := networks[network]
	if !ok {
		return "", operations.NewError(http.StatusNotFound, fmt.Sprintf("unknown network %q. Available: %v", network, slices.Sorted(maps.Keys(networks))))
	}

	return baseURL, nil
}

func cbtGet[R any](ctx context.Context, s *service, network, path string, params url.Values) (R, error) {
	var result R

	baseURL, err := s.cbtBaseURL(network)
	if err != nil {
		return result, err
	}

	requestURL := strings.TrimRight(baseURL, "/") + path
	if len(params) > 0 {
		requestURL += "?" + params.Encode()
	}

	requestCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, requestURL, nil)
	if err != nil {
		return result, fmt.Errorf("creating CBT request: %w", err)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return result, operations.NewError(http.StatusBadGateway, fmt.Sprintf("executing CBT request: %v", err))
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, cbtMaxResponseSize+1))
	if err != nil {
		return result, operations.NewError(http.StatusBadGateway, fmt.Sprintf("reading CBT response: %v", err))
	}

	if len(body) > cbtMaxResponseSize {
		return result, operations.NewError(http.StatusBadGateway, fmt.Sprintf("CBT answered with more than %d bytes", cbtMaxResponseSize))
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var failure struct {
			Error string `json:"error"`
		}

		message := strings.TrimSpace(string(body))
		if json.Unmarshal(body, &failure) == nil && failure.Error != "" {
			message = "CBT: " + failure.Error
		}

		return result, operations.NewError(resp.StatusCode, message)
	}

	result, err = operations.DecodeResult[R](body)
	if err != nil {
		return result, operations.NewError(http.StatusBadGateway, fmt.Sprintf("CBT answered %s with something else: %v", path, err))
	}

	return result, nil
}
