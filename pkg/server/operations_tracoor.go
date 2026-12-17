package server

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

const defaultTracoorListLimit = 100

type tracoorArtifact struct {
	listKey       string
	listPath      string
	countPath     string
	uniquePath    string
	stringFilters []string
	numberFilters []string
	uniqueFields  []string
}

var tracoorArtifacts = map[string]tracoorArtifact{
	"beacon_state": {
		listKey:       "beacon_states",
		listPath:      "/v1/api/list-beacon-state",
		countPath:     "/v1/api/count-beacon-state",
		uniquePath:    "/v1/api/list-unique-beacon-state-values",
		stringFilters: []string{"node", "state_root", "node_version", "beacon_implementation", "before", "after"},
		numberFilters: []string{"slot", "epoch"},
		uniqueFields:  []string{"node", "slot", "epoch", "state_root", "node_version", "network", "beacon_implementation"},
	},
	"beacon_block": {
		listKey:       "beacon_blocks",
		listPath:      "/v1/api/list-beacon-block",
		countPath:     "/v1/api/count-beacon-block",
		uniquePath:    "/v1/api/list-unique-beacon-block-values",
		stringFilters: []string{"node", "block_root", "node_version", "beacon_implementation", "before", "after"},
		numberFilters: []string{"slot", "epoch"},
		uniqueFields:  []string{"node", "slot", "epoch", "block_root", "node_version", "network", "beacon_implementation"},
	},
	"beacon_bad_block": {
		listKey:       "beacon_bad_blocks",
		listPath:      "/v1/api/list-beacon-bad-block",
		countPath:     "/v1/api/count-beacon-bad-block",
		uniquePath:    "/v1/api/list-unique-beacon-bad-block-values",
		stringFilters: []string{"node", "block_root", "node_version", "beacon_implementation", "before", "after"},
		numberFilters: []string{"slot", "epoch"},
		uniqueFields:  []string{"node", "slot", "epoch", "block_root", "node_version", "network", "beacon_implementation"},
	},
	"beacon_bad_blob": {
		listKey:       "beacon_bad_blobs",
		listPath:      "/v1/api/list-beacon-bad-blob",
		countPath:     "/v1/api/count-beacon-bad-blob",
		uniquePath:    "/v1/api/list-unique-beacon-bad-blob-values",
		stringFilters: []string{"node", "block_root", "node_version", "beacon_implementation", "before", "after"},
		numberFilters: []string{"slot", "epoch", "index"},
		uniqueFields:  []string{"node", "slot", "epoch", "block_root", "node_version", "network", "beacon_implementation", "index"},
	},
	"execution_block_trace": {
		listKey:       "execution_block_traces",
		listPath:      "/v1/api/list-execution-block-trace",
		countPath:     "/v1/api/count-execution-block-trace",
		uniquePath:    "/v1/api/list-unique-execution-block-trace-values",
		stringFilters: []string{"node", "block_hash", "node_version", "execution_implementation", "before", "after"},
		numberFilters: []string{"block_number"},
		uniqueFields:  []string{"node", "block_hash", "block_number", "network", "node_version", "execution_implementation"},
	},
	"execution_bad_block": {
		listKey:       "execution_bad_blocks",
		listPath:      "/v1/api/list-execution-bad-block",
		countPath:     "/v1/api/count-execution-bad-block",
		uniquePath:    "/v1/api/list-unique-execution-bad-block-values",
		stringFilters: []string{"node", "block_hash", "block_extra_data", "node_version", "execution_implementation", "before", "after"},
		numberFilters: []string{"block_number"},
		uniqueFields:  []string{"node", "block_hash", "block_number", "network", "node_version", "execution_implementation", "block_extra_data"},
	},
}

func (s *service) tracoorBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.TracoorListNetworks, func(context.Context, struct{}) (operations.ServiceNetworks, error) {
			return s.listServiceNetworks(tracoorService)
		}),
		operations.Bind(operations.TracoorGetConfig, func(ctx context.Context, args operations.ServiceNetworkArgs) (operations.TracoorConfig, error) {
			return tracoorPost[operations.TracoorConfig](ctx, s, args.Network, "/v1/api/get-config", map[string]any{})
		}),
		operations.Bind(operations.TracoorListArtifacts, s.tracoorListArtifacts),
		operations.Bind(operations.TracoorCountArtifacts, s.tracoorCountArtifacts),
		operations.Bind(operations.TracoorListUniqueValues, s.tracoorListUniqueValues),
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

func tracoorPost[R any](ctx context.Context, s *service, network, path string, payload any) (R, error) {
	body, err := s.serviceRequest(ctx, tracoorService, network, http.MethodPost, path, nil, payload)
	if err != nil {
		var result R

		return result, err
	}

	return decodeServiceAnswer[R](tracoorService, body)
}

func (s *service) tracoorListArtifacts(ctx context.Context, args operations.TracoorListArtifactsArgs) (operations.TracoorCaptures, error) {
	spec := tracoorArtifacts[args.Artifact]
	captures := operations.TracoorCaptures{Artifact: args.Artifact}

	payload, err := tracoorFilterPayload(args.Artifact, spec, args)
	if err != nil {
		return captures, err
	}

	if args.ID != "" {
		payload["id"] = args.ID
	}

	limit := args.Limit
	if limit == 0 {
		limit = defaultTracoorListLimit
	}

	pagination := map[string]any{"limit": limit, "offset": args.Offset}
	if args.OrderBy != "" {
		pagination["order_by"] = args.OrderBy
	}

	payload["pagination"] = pagination

	answer, err := tracoorPost[map[string]json.RawMessage](ctx, s, args.Network, spec.listPath, payload)
	if err != nil {
		return captures, err
	}

	list, ok := answer[spec.listKey]
	if !ok {
		return captures, operations.NewError(http.StatusBadGateway, fmt.Sprintf("unexpected Tracoor answer: it has no %s", spec.listKey))
	}

	captures.Captures, err = decodeServiceAnswer[[]operations.TracoorCapture](tracoorService, list)

	return captures, err
}

func (s *service) tracoorCountArtifacts(ctx context.Context, args operations.TracoorCountArtifactsArgs) (operations.TracoorCount, error) {
	spec := tracoorArtifacts[args.Artifact]
	count := operations.TracoorCount{Artifact: args.Artifact}

	payload, err := tracoorFilterPayload(args.Artifact, spec, args)
	if err != nil {
		return count, err
	}

	// Tracoor sends the count as a decimal string, and null for none.
	answer, err := tracoorPost[struct {
		Count *json.Number `json:"count" required:"true" nullable:"true"`
	}](ctx, s, args.Network, spec.countPath, payload)
	if err != nil || answer.Count == nil {
		return count, err
	}

	count.Count, err = strconv.ParseUint(answer.Count.String(), 10, 64)
	if err != nil {
		return count, operations.NewError(http.StatusBadGateway, fmt.Sprintf("unexpected Tracoor answer: count %q is not a count", answer.Count))
	}

	return count, nil
}

func (s *service) tracoorListUniqueValues(ctx context.Context, args operations.TracoorListUniqueValuesArgs) (operations.TracoorUniqueValues, error) {
	spec := tracoorArtifacts[args.Artifact]

	if len(args.Fields) == 0 {
		return nil, operations.NewError(http.StatusBadRequest, fmt.Sprintf("fields is required (one or more of %v)", spec.uniqueFields))
	}

	for _, field := range args.Fields {
		if !slices.Contains(spec.uniqueFields, field) {
			return nil, operations.NewError(http.StatusBadRequest, fmt.Sprintf("unknown field %q for %s. Available: %v", field, args.Artifact, spec.uniqueFields))
		}
	}

	answer, err := tracoorPost[operations.TracoorUniqueValues](ctx, s, args.Network, spec.uniquePath, map[string]any{"fields": args.Fields})
	if err != nil {
		return nil, err
	}

	values := make(operations.TracoorUniqueValues, len(args.Fields))
	for _, field := range args.Fields {
		values[field] = append([]string{}, answer[field]...)
	}

	return values, nil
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
