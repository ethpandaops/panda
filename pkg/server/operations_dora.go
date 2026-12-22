package server

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

const defaultDoraValidatorLimit = 100

func (s *service) doraBindings() []operations.Binding {
	return []operations.Binding{
		bindServiceNetworks(s, operations.DoraListNetworks, doraService),
		operations.Bind(operations.DoraGetNetworkOverview, func(ctx context.Context, args operations.ServiceNetworkArgs) (operations.Media, error) {
			return s.doraGet(ctx, args.Network, "/api/v1/network/overview", nil)
		}),
		operations.Bind(operations.DoraGetValidator, func(ctx context.Context, args operations.DoraGetValidatorArgs) (operations.Media, error) {
			return s.doraGet(ctx, args.Network, "/api/v1/validator/"+url.PathEscape(args.IndexOrPubkey), nil)
		}),
		operations.Bind(operations.DoraGetValidators, func(ctx context.Context, args operations.DoraGetValidatorsArgs) (operations.Media, error) {
			query := queryParams("status", args.Status)
			query.Set("limit", strconv.FormatUint(cmp.Or(args.Limit, defaultDoraValidatorLimit), 10))

			return s.doraGet(ctx, args.Network, "/api/v1/validators", query)
		}),
		operations.Bind(operations.DoraGetSlot, func(ctx context.Context, args operations.DoraSlotArgs) (operations.Media, error) {
			return s.doraGet(ctx, args.Network, "/api/v1/slot/"+url.PathEscape(args.SlotOrHash), nil)
		}),
		operations.Bind(operations.DoraGetEpoch, func(ctx context.Context, args operations.DoraGetEpochArgs) (operations.Media, error) {
			return s.doraGet(ctx, args.Network, "/api/v1/epoch/"+url.PathEscape(args.Epoch), nil)
		}),
		operations.Bind(operations.DoraLinkValidator, func(_ context.Context, args operations.DoraGetValidatorArgs) (operations.Link, error) {
			return s.serviceLink(doraService, args.Network, "/validator/"+url.PathEscape(args.IndexOrPubkey))
		}),
		operations.Bind(operations.DoraLinkSlot, func(_ context.Context, args operations.DoraSlotArgs) (operations.Link, error) {
			return s.serviceLink(doraService, args.Network, "/slot/"+url.PathEscape(args.SlotOrHash))
		}),
		operations.Bind(operations.DoraLinkEpoch, func(_ context.Context, args operations.DoraLinkEpochArgs) (operations.Link, error) {
			return s.serviceLink(doraService, args.Network, "/epoch/"+url.PathEscape(args.Epoch))
		}),
		operations.Bind(operations.DoraLinkAddress, func(_ context.Context, args operations.DoraLinkAddressArgs) (operations.Link, error) {
			return s.serviceLink(doraService, args.Network, "/address/"+url.PathEscape(args.Address))
		}),
		operations.Bind(operations.DoraLinkBlock, func(_ context.Context, args operations.DoraLinkBlockArgs) (operations.Link, error) {
			return s.serviceLink(doraService, args.Network, "/block/"+url.PathEscape(args.NumberOrHash))
		}),
	}
}

func (s *service) doraGet(ctx context.Context, network, path string, query url.Values) (operations.Media, error) {
	body, err := s.serviceRequest(ctx, doraService, network, http.MethodGet, path, query, nil)
	if err != nil {
		return operations.Media{}, err
	}

	// Dora reports some failures with HTTP 200 and the reason in status.
	var answer struct {
		Status string `json:"status"`
	}

	if json.Unmarshal(body, &answer) == nil && answer.Status != "" && !strings.EqualFold(answer.Status, "OK") {
		return operations.Media{}, operations.NewError(http.StatusBadGateway, "dora API error: "+answer.Status)
	}

	return operations.JSON(body), nil
}
