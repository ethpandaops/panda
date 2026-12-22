package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

const defaultTracoorListLimit = 100

type tracoorArtifact struct {
	listPath      string
	countPath     string
	uniquePath    string
	stringFilters []string
	numberFilters []string
	uniqueFields  []string
}

var tracoorArtifacts = map[string]tracoorArtifact{
	"beacon_state": {
		listPath:      "/v1/api/list-beacon-state",
		countPath:     "/v1/api/count-beacon-state",
		uniquePath:    "/v1/api/list-unique-beacon-state-values",
		stringFilters: []string{"node", "state_root", "node_version", "beacon_implementation", "before", "after"},
		numberFilters: []string{"slot", "epoch"},
		uniqueFields:  []string{"node", "slot", "epoch", "state_root", "node_version", "network", "beacon_implementation"},
	},
	"beacon_block": {
		listPath:      "/v1/api/list-beacon-block",
		countPath:     "/v1/api/count-beacon-block",
		uniquePath:    "/v1/api/list-unique-beacon-block-values",
		stringFilters: []string{"node", "block_root", "node_version", "beacon_implementation", "before", "after"},
		numberFilters: []string{"slot", "epoch"},
		uniqueFields:  []string{"node", "slot", "epoch", "block_root", "node_version", "network", "beacon_implementation"},
	},
	"beacon_bad_block": {
		listPath:      "/v1/api/list-beacon-bad-block",
		countPath:     "/v1/api/count-beacon-bad-block",
		uniquePath:    "/v1/api/list-unique-beacon-bad-block-values",
		stringFilters: []string{"node", "block_root", "node_version", "beacon_implementation", "before", "after"},
		numberFilters: []string{"slot", "epoch"},
		uniqueFields:  []string{"node", "slot", "epoch", "block_root", "node_version", "network", "beacon_implementation"},
	},
	"beacon_bad_blob": {
		listPath:      "/v1/api/list-beacon-bad-blob",
		countPath:     "/v1/api/count-beacon-bad-blob",
		uniquePath:    "/v1/api/list-unique-beacon-bad-blob-values",
		stringFilters: []string{"node", "block_root", "node_version", "beacon_implementation", "before", "after"},
		numberFilters: []string{"slot", "epoch", "index"},
		uniqueFields:  []string{"node", "slot", "epoch", "block_root", "node_version", "network", "beacon_implementation", "index"},
	},
	"execution_block_trace": {
		listPath:      "/v1/api/list-execution-block-trace",
		countPath:     "/v1/api/count-execution-block-trace",
		uniquePath:    "/v1/api/list-unique-execution-block-trace-values",
		stringFilters: []string{"node", "block_hash", "node_version", "execution_implementation", "before", "after"},
		numberFilters: []string{"block_number"},
		uniqueFields:  []string{"node", "block_hash", "block_number", "network", "node_version", "execution_implementation"},
	},
	"execution_bad_block": {
		listPath:      "/v1/api/list-execution-bad-block",
		countPath:     "/v1/api/count-execution-bad-block",
		uniquePath:    "/v1/api/list-unique-execution-bad-block-values",
		stringFilters: []string{"node", "block_hash", "block_extra_data", "node_version", "execution_implementation", "before", "after"},
		numberFilters: []string{"block_number"},
		uniqueFields:  []string{"node", "block_hash", "block_number", "network", "node_version", "execution_implementation", "block_extra_data"},
	},
}

func (s *service) tracoorBindings() []operations.Binding {
	post := func(ctx context.Context, network, path string, payload any) (operations.Media, error) {
		return s.servicePass(ctx, tracoorService, network, http.MethodPost, path, nil, payload)
	}

	return []operations.Binding{
		bindServiceNetworks(s, operations.TracoorListNetworks, tracoorService),
		operations.Bind(operations.TracoorGetConfig, func(ctx context.Context, args operations.ServiceNetworkArgs) (operations.Media, error) {
			return post(ctx, args.Network, "/v1/api/get-config", map[string]any{})
		}),
		operations.Bind(operations.TracoorListArtifacts, func(ctx context.Context, args operations.TracoorListArtifactsArgs) (operations.Media, error) {
			spec := tracoorArtifacts[args.Artifact]

			payload, err := tracoorFilterPayload(args.Artifact, spec, args)
			if err != nil {
				return operations.Media{}, err
			}

			if args.ID != "" {
				payload["id"] = args.ID
			}

			pagination := map[string]any{"limit": cmp.Or(args.Limit, defaultTracoorListLimit), "offset": args.Offset}
			if args.OrderBy != "" {
				pagination["order_by"] = args.OrderBy
			}

			payload["pagination"] = pagination

			return post(ctx, args.Network, spec.listPath, payload)
		}),
		operations.Bind(operations.TracoorCountArtifacts, func(ctx context.Context, args operations.TracoorCountArtifactsArgs) (operations.Media, error) {
			spec := tracoorArtifacts[args.Artifact]

			payload, err := tracoorFilterPayload(args.Artifact, spec, args)
			if err != nil {
				return operations.Media{}, err
			}

			return post(ctx, args.Network, spec.countPath, payload)
		}),
		operations.Bind(operations.TracoorListUniqueValues, func(ctx context.Context, args operations.TracoorListUniqueValuesArgs) (operations.Media, error) {
			spec := tracoorArtifacts[args.Artifact]

			if len(args.Fields) == 0 {
				return operations.Media{}, operations.NewError(http.StatusBadRequest, fmt.Sprintf("fields is required (one or more of %v)", spec.uniqueFields))
			}

			for _, field := range args.Fields {
				if !slices.Contains(spec.uniqueFields, field) {
					return operations.Media{}, operations.NewError(http.StatusBadRequest, fmt.Sprintf("unknown field %q for %s. Available: %v", field, args.Artifact, spec.uniqueFields))
				}
			}

			return post(ctx, args.Network, spec.uniquePath, map[string]any{"fields": args.Fields})
		}),
		operations.Bind(operations.TracoorDownloadURL, func(_ context.Context, args operations.TracoorDownloadURLArgs) (operations.Link, error) {
			return s.serviceLink(tracoorService, args.Network, "/download/"+args.Artifact+"/"+url.PathEscape(args.ID))
		}),
		operations.Bind(operations.TracoorLinkArtifact, func(_ context.Context, args operations.TracoorLinkArtifactArgs) (operations.Link, error) {
			path := "/" + args.Artifact
			if args.ID != "" {
				path += "/" + url.PathEscape(args.ID)
			}

			return s.serviceLink(tracoorService, args.Network, path)
		}),
	}
}

func tracoorFilterPayload(artifact string, spec tracoorArtifact, args any) (map[string]any, error) {
	encoded, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("encoding Tracoor filters: %w", err)
	}

	var set map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &set); err != nil {
		return nil, fmt.Errorf("encoding Tracoor filters: %w", err)
	}

	filters := slices.Concat(spec.stringFilters, spec.numberFilters)
	payload := make(map[string]any, len(set))

	for _, key := range slices.Sorted(maps.Keys(set)) {
		switch {
		case slices.Contains([]string{"network", "artifact", "id", "limit", "offset", "order_by"}, key):
		case slices.Contains(filters, key):
			payload[key] = set[key]
		default:
			return nil, operations.NewError(http.StatusBadRequest, fmt.Sprintf("%s does not filter %s; its filters are %s", key, artifact, strings.Join(filters, ", ")))
		}
	}

	return payload, nil
}
