package server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

func (s *service) cbtBindings() []operations.Binding {
	get := func(ctx context.Context, network, path string, query url.Values) (operations.Media, error) {
		return s.servicePass(ctx, cbtService, network, http.MethodGet, "/api/v1"+path, query, nil)
	}

	return []operations.Binding{
		bindServiceNetworks(s, operations.CBTListNetworks, cbtService),
		operations.Bind(operations.CBTListModels, func(ctx context.Context, args operations.CBTListModelsArgs) (operations.Media, error) {
			return get(ctx, args.Network, "/models", queryParams("type", args.Type, "database", args.Database, "search", args.Search))
		}),
		operations.Bind(operations.CBTListExternalModels, func(ctx context.Context, args operations.CBTListExternalModelsArgs) (operations.Media, error) {
			return get(ctx, args.Network, "/models/external", queryParams("database", args.Database))
		}),
		operations.Bind(operations.CBTGetExternalModel, func(ctx context.Context, args operations.CBTModelArgs) (operations.Media, error) {
			return get(ctx, args.Network, "/models/external/"+url.PathEscape(args.ID), nil)
		}),
		operations.Bind(operations.CBTGetExternalBounds, func(ctx context.Context, args operations.CBTExternalBoundsArgs) (operations.Media, error) {
			return get(ctx, args.Network, "/models/external/"+oneOrAll(args.ID, "bounds"), nil)
		}),
		operations.Bind(operations.CBTListTransformations, func(ctx context.Context, args operations.CBTListTransformationsArgs) (operations.Media, error) {
			return get(ctx, args.Network, "/models/transformations", queryParams("database", args.Database, "type", args.Type, "status", args.Status))
		}),
		operations.Bind(operations.CBTGetTransformation, func(ctx context.Context, args operations.CBTModelArgs) (operations.Media, error) {
			return get(ctx, args.Network, "/models/transformations/"+url.PathEscape(args.ID), nil)
		}),
		operations.Bind(operations.CBTGetTransformationCoverage, func(ctx context.Context, args operations.CBTTransformationsArgs) (operations.Media, error) {
			return get(ctx, args.Network, "/models/transformations/"+oneOrAll(args.ID, "coverage"), cbtDatabase(args))
		}),
		operations.Bind(operations.CBTDebugCoverage, func(ctx context.Context, args operations.CBTDebugCoverageArgs) (operations.Media, error) {
			return get(ctx, args.Network, fmt.Sprintf("/models/transformations/%s/coverage/%d", url.PathEscape(args.ID), args.Position), nil)
		}),
		operations.Bind(operations.CBTGetScheduledRuns, func(ctx context.Context, args operations.CBTTransformationsArgs) (operations.Media, error) {
			return get(ctx, args.Network, "/models/transformations/"+oneOrAll(args.ID, "runs"), cbtDatabase(args))
		}),
		operations.Bind(operations.CBTGetIntervalTypes, func(ctx context.Context, args operations.CBTNetworkArgs) (operations.Media, error) {
			return get(ctx, args.Network, "/interval/types", nil)
		}),
		operations.Bind(operations.CBTLinkModel, func(_ context.Context, args operations.CBTModelArgs) (operations.Link, error) {
			database, table, _ := strings.Cut(args.ID, ".")

			return s.serviceLink(cbtService, args.Network, "/models/"+url.PathEscape(database)+"/"+url.PathEscape(table))
		}),
	}
}

func oneOrAll(id, resource string) string {
	if id == "" {
		return resource
	}

	return url.PathEscape(id) + "/" + resource
}

func cbtDatabase(args operations.CBTTransformationsArgs) url.Values {
	if args.ID != "" {
		return nil
	}

	return queryParams("database", args.Database)
}
