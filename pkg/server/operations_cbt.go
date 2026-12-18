package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

func (s *service) cbtBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.CBTListNetworks, func(context.Context, struct{}) (operations.ServiceNetworks, error) {
			return s.listServiceNetworks(cbtService)
		}),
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

func (s *service) cbtLinkModel(_ context.Context, args operations.CBTModelArgs) (operations.Link, error) {
	linkPath := "/models/" + url.PathEscape(args.ID)
	if database, table, ok := strings.Cut(args.ID, "."); ok {
		linkPath = "/models/" + url.PathEscape(database) + "/" + url.PathEscape(table)
	}

	return s.serviceLink(cbtService, args.Network, linkPath)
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

func cbtGet[R any](ctx context.Context, s *service, network, path string, params url.Values) (R, error) {
	var result R

	body, err := s.serviceRequest(ctx, cbtService, network, http.MethodGet, path, params, nil)
	if err != nil {
		return result, cbtFailure(err)
	}

	result, err = operations.DecodeResult[R](body)
	if err != nil {
		return result, operations.NewError(http.StatusBadGateway, fmt.Sprintf("CBT answered %s with something else: %v", path, err))
	}

	return result, nil
}

func cbtFailure(err error) error {
	var (
		failed *operations.Error
		answer struct {
			Error string `json:"error"`
		}
	)

	if errors.As(err, &failed) && json.Unmarshal([]byte(failed.Error()), &answer) == nil && answer.Error != "" {
		return operations.NewError(failed.Status, "CBT: "+answer.Error)
	}

	return err
}
