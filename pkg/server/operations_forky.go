package server

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

const defaultForkyListLimit = 100

func (s *service) forkyBindings() []operations.Binding {
	get := func(ctx context.Context, network, path string) (operations.Media, error) {
		return s.servicePass(ctx, forkyService, network, http.MethodGet, path, nil, nil)
	}

	list := func(op *operations.Operation[operations.ForkyFilterArgs, operations.Media], path string) operations.Binding {
		return operations.Bind(op, func(ctx context.Context, args operations.ForkyFilterArgs) (operations.Media, error) {
			return s.servicePass(ctx, forkyService, args.Network, http.MethodPost, path, nil, forkyMetadataQuery(args))
		})
	}

	return []operations.Binding{
		bindServiceNetworks(s, operations.ForkyListNetworks, forkyService),
		operations.Bind(operations.ForkyGetNow, func(ctx context.Context, args operations.ServiceNetworkArgs) (operations.Media, error) {
			return get(ctx, args.Network, "/api/v1/ethereum/now")
		}),
		operations.Bind(operations.ForkyGetSpec, func(ctx context.Context, args operations.ServiceNetworkArgs) (operations.Media, error) {
			return get(ctx, args.Network, "/api/v1/ethereum/spec")
		}),
		operations.Bind(operations.ForkyGetFrame, func(ctx context.Context, args operations.ForkyFrameArgs) (operations.Media, error) {
			return get(ctx, args.Network, "/api/v1/frames/"+url.PathEscape(args.FrameID))
		}),
		list(operations.ForkyListFrames, "/api/v1/metadata"),
		list(operations.ForkyListNodes, "/api/v1/metadata/nodes"),
		list(operations.ForkyListSlots, "/api/v1/metadata/slots"),
		list(operations.ForkyListEpochs, "/api/v1/metadata/epochs"),
		list(operations.ForkyListLabels, "/api/v1/metadata/labels"),
		operations.Bind(operations.ForkyLinkFrame, func(_ context.Context, args operations.ForkyFrameArgs) (operations.Link, error) {
			return s.serviceLink(forkyService, args.Network, "/snapshot/"+url.PathEscape(args.FrameID))
		}),
		operations.Bind(operations.ForkyLinkNode, func(_ context.Context, args operations.ForkyLinkNodeArgs) (operations.Link, error) {
			return s.serviceLink(forkyService, args.Network, "/node/"+forkyEscapePath(args.Node))
		}),
	}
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
		Pagination: forkyPagination{Limit: cmp.Or(args.Limit, defaultForkyListLimit), Offset: args.Offset},
	}
}

func forkyEscapePath(identifier string) string {
	segments := strings.Split(identifier, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}

	return strings.Join(segments, "/")
}
