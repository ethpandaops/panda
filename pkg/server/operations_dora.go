package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

const (
	defaultSlotsPerEpoch      = 32
	defaultDoraValidatorLimit = 100
)

func (s *service) doraBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.DoraListNetworks, func(context.Context, struct{}) (operations.ServiceNetworks, error) {
			return s.listServiceNetworks(doraService)
		}),
		operations.Bind(operations.DoraGetNetworkOverview, s.doraGetNetworkOverview),
		operations.Bind(operations.DoraGetValidator, s.doraGetValidator),
		operations.Bind(operations.DoraGetValidators, s.doraGetValidators),
		operations.Bind(operations.DoraGetSlot, func(ctx context.Context, args operations.DoraSlotArgs) (operations.DoraSlot, error) {
			return doraGet[operations.DoraSlot](ctx, s, args.Network, "/api/v1/slot/"+url.PathEscape(args.SlotOrHash), nil)
		}),
		operations.Bind(operations.DoraGetEpoch, func(ctx context.Context, args operations.DoraGetEpochArgs) (operations.DoraEpoch, error) {
			return doraGet[operations.DoraEpoch](ctx, s, args.Network, "/api/v1/epoch/"+url.PathEscape(args.Epoch), nil)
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

func doraGet[R any](ctx context.Context, s *service, network, path string, query url.Values) (R, error) {
	var result R

	body, err := s.serviceRequest(ctx, doraService, network, http.MethodGet, path, query, nil)
	if err != nil {
		return result, err
	}

	answer, err := doraAnswer(body)
	if err != nil {
		return result, err
	}

	if !strings.EqualFold(answer.Status, "OK") {
		return result, operations.NewError(http.StatusBadGateway, "dora API error: "+answer.Status)
	}

	return decodeServiceAnswer[R](doraService, answer.Data)
}

type doraEnvelope struct {
	Status string          `json:"status"`
	Data   json.RawMessage `json:"data"`
}

func doraAnswer(body []byte) (doraEnvelope, error) {
	var answer doraEnvelope

	if err := json.Unmarshal(body, &answer); err != nil {
		return answer, operations.NewError(http.StatusBadGateway, fmt.Sprintf("invalid Dora JSON response: %v", err))
	}

	return answer, nil
}

func (s *service) doraGetNetworkOverview(ctx context.Context, args operations.ServiceNetworkArgs) (operations.DoraNetworkOverview, error) {
	overview, err := doraGet[operations.DoraNetworkOverview](ctx, s, args.Network, "/api/v1/network/overview", nil)
	if err != nil {
		return overview, err
	}

	slotsPerEpoch := uint64(defaultSlotsPerEpoch)

	switch {
	case overview.CurrentState != nil && overview.CurrentState.SlotsPerEpoch > 0:
		slotsPerEpoch = overview.CurrentState.SlotsPerEpoch
	case overview.Metadata.SlotsPerEpoch > 0:
		slotsPerEpoch = overview.Metadata.SlotsPerEpoch
	}

	overview.CurrentEpochStartSlot = overview.CurrentEpoch * slotsPerEpoch
	overview.FinalizedEpochStartSlot = overview.FinalizedEpoch * slotsPerEpoch

	return overview, nil
}

func (s *service) doraGetValidators(ctx context.Context, args operations.DoraGetValidatorsArgs) (operations.DoraValidators, error) {
	limit := args.Limit
	if limit == 0 {
		limit = defaultDoraValidatorLimit
	}

	query := url.Values{"limit": {strconv.FormatUint(limit, 10)}}
	if args.Status != "" {
		query.Set("status", args.Status)
	}

	return doraGet[operations.DoraValidators](ctx, s, args.Network, "/api/v1/validators", query)
}

func (s *service) doraGetValidator(ctx context.Context, args operations.DoraGetValidatorArgs) (operations.DoraValidator, error) {
	var validator operations.DoraValidator

	// Dora answers an unknown index with 200, status OK and an empty list, and
	// an unknown pubkey with 400 and an "ERROR: ... not found" status.
	body, err := s.serviceRequest(ctx, doraService, args.Network, http.MethodGet, "/api/v1/validator/"+url.PathEscape(args.IndexOrPubkey), nil, nil)

	var failed *operations.Error

	switch {
	case err == nil:
	case errors.As(err, &failed) && failed.Status == http.StatusBadRequest:
		body = []byte(failed.Error())
	default:
		return validator, err
	}

	answer, err := doraAnswer(body)
	if err != nil {
		return validator, err
	}

	data := bytes.TrimSpace(answer.Data)
	notFound := bytes.Equal(data, []byte("[]")) || strings.HasSuffix(answer.Status, " not found")

	switch {
	case notFound:
		return validator, operations.NewError(http.StatusNotFound, fmt.Sprintf("Dora has no validator %s on %s", args.IndexOrPubkey, args.Network))
	case !strings.EqualFold(answer.Status, "OK"):
		return validator, operations.NewError(http.StatusBadGateway, "dora API error: "+answer.Status)
	}

	validator, err = operations.DecodeResult[operations.DoraValidator](data)
	if err != nil {
		return validator, operations.NewError(http.StatusBadGateway, fmt.Sprintf("Dora answered with something other than one validator: %v", err))
	}

	return validator, nil
}
