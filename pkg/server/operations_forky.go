package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

const defaultForkyListLimit = 100

func (s *service) forkyBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.ForkyListNetworks, func(context.Context, struct{}) (operations.ServiceNetworks, error) {
			return s.listServiceNetworks(forkyService)
		}),
		operations.Bind(operations.ForkyGetNow, func(ctx context.Context, args operations.ServiceNetworkArgs) (operations.ForkyNow, error) {
			return forkyGet[operations.ForkyNow](ctx, s, args.Network, http.MethodGet, "/api/v1/ethereum/now", nil)
		}),
		operations.Bind(operations.ForkyGetSpec, func(ctx context.Context, args operations.ServiceNetworkArgs) (operations.ForkySpec, error) {
			return forkyGet[operations.ForkySpec](ctx, s, args.Network, http.MethodGet, "/api/v1/ethereum/spec", nil)
		}),
		operations.Bind(operations.ForkyGetFrame, func(ctx context.Context, args operations.ForkyFrameArgs) (operations.ForkyFrame, error) {
			answer, err := forkyGet[struct {
				Frame operations.ForkyFrame `json:"frame" required:"true"`
			}](ctx, s, args.Network, http.MethodGet, "/api/v1/frames/"+url.PathEscape(args.FrameID), nil)

			return answer.Frame, err
		}),
		operations.Bind(operations.ForkyListFrames, func(ctx context.Context, args operations.ForkyFilterArgs) (operations.ForkyFrames, error) {
			return forkyListing(ctx, s, "/api/v1/metadata", args, func(r *operations.ForkyFrames) *uint64 { return &r.Total })
		}),
		operations.Bind(operations.ForkyListNodes, func(ctx context.Context, args operations.ForkyFilterArgs) (operations.ForkyNodes, error) {
			return forkyListing(ctx, s, "/api/v1/metadata/nodes", args, func(r *operations.ForkyNodes) *uint64 { return &r.Total })
		}),
		operations.Bind(operations.ForkyListSlots, func(ctx context.Context, args operations.ForkyFilterArgs) (operations.ForkySlots, error) {
			return forkyListing(ctx, s, "/api/v1/metadata/slots", args, func(r *operations.ForkySlots) *uint64 { return &r.Total })
		}),
		operations.Bind(operations.ForkyListEpochs, func(ctx context.Context, args operations.ForkyFilterArgs) (operations.ForkyEpochs, error) {
			return forkyListing(ctx, s, "/api/v1/metadata/epochs", args, func(r *operations.ForkyEpochs) *uint64 { return &r.Total })
		}),
		operations.Bind(operations.ForkyListLabels, func(ctx context.Context, args operations.ForkyFilterArgs) (operations.ForkyLabels, error) {
			return forkyListing(ctx, s, "/api/v1/metadata/labels", args, func(r *operations.ForkyLabels) *uint64 { return &r.Total })
		}),
		operations.Bind(operations.ForkyLinkFrame, func(_ context.Context, args operations.ForkyFrameArgs) (operations.Link, error) {
			return s.serviceLink(forkyService, args.Network, "/snapshot/"+url.PathEscape(args.FrameID))
		}),
		operations.Bind(operations.ForkyLinkNode, func(_ context.Context, args operations.ForkyLinkNodeArgs) (operations.Link, error) {
			return s.serviceLink(forkyService, args.Network, "/node/"+forkyEscapePath(args.Node))
		}),
	}
}

func forkyGet[R any](ctx context.Context, s *service, network, method, path string, payload any) (R, error) {
	answer, err := forkyData(ctx, s, network, method, path, payload)
	if err != nil {
		var result R

		return result, err
	}

	return decodeServiceAnswer[R](forkyService, answer)
}

func forkyData(ctx context.Context, s *service, network, method, path string, payload any) (json.RawMessage, error) {
	body, err := s.serviceRequest(ctx, forkyService, network, method, path, nil, payload)
	if err != nil {
		return nil, err
	}

	answer, err := decodeServiceAnswer[struct {
		Data json.RawMessage `json:"data" required:"true"`
	}](forkyService, body)

	return answer.Data, err
}

func forkyListing[R any](ctx context.Context, s *service, path string, args operations.ForkyFilterArgs, total func(*R) *uint64) (R, error) {
	var result R

	data, err := forkyData(ctx, s, args.Network, http.MethodPost, path, forkyMetadataQuery(args))
	if err != nil {
		return result, err
	}

	page, err := decodeServiceAnswer[struct {
		Pagination struct {
			Total uint64 `json:"total" required:"true"`
		} `json:"pagination" required:"true"`
	}](forkyService, data)
	if err != nil {
		return result, err
	}

	result, err = decodeServiceAnswer[R](forkyService, data)
	if err != nil {
		return result, err
	}

	*total(&result) = page.Pagination.Total

	return result, nil
}

type forkyQuery struct {
	Filter     forkyFilter     `json:"filter"`
	Pagination forkyPagination `json:"pagination"`
}

type forkyFilter struct {
	Node            string   `json:"node,omitempty"`
	Slot            *uint64  `json:"slot,omitempty"`
	Epoch           *uint64  `json:"epoch,omitempty"`
	Labels          []string `json:"labels,omitempty"`
	ConsensusClient string   `json:"consensus_client,omitempty"`
	EventSource     string   `json:"event_source,omitempty"`
	Before          string   `json:"before,omitempty"`
	After           string   `json:"after,omitempty"`
}

type forkyPagination struct {
	Limit  uint64 `json:"limit"`
	Offset uint64 `json:"offset"`
}

func forkyMetadataQuery(args operations.ForkyFilterArgs) forkyQuery {
	limit := args.Limit
	if limit == 0 {
		limit = defaultForkyListLimit
	}

	return forkyQuery{
		Filter: forkyFilter{
			Node:            args.Node,
			Slot:            args.Slot,
			Epoch:           args.Epoch,
			Labels:          args.Labels,
			ConsensusClient: args.ConsensusClient,
			EventSource:     args.EventSource,
			Before:          args.Before,
			After:           args.After,
		},
		Pagination: forkyPagination{Limit: limit, Offset: args.Offset},
	}
}

func forkyEscapePath(identifier string) string {
	segments := strings.Split(identifier, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}

	return strings.Join(segments, "/")
}
