package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ethpandaops/panda/pkg/operations"
)

const defaultSlotsPerEpoch = 32

func (s *service) doraBindings() []operations.Binding {
	return []operations.Binding{
		bindHandler(operations.DoraListNetworks, func(w http.ResponseWriter, _ *http.Request) {
			s.handleDoraListNetworks(w)
		}),
		bindHandler(operations.DoraGetBaseURL, s.handleDoraBaseURL),
		bindHandler(operations.DoraGetNetworkOverview, s.handleDoraNetworkOverview),
		operations.Bind(operations.DoraGetValidator, s.doraGetValidator),
		bindHandler(operations.DoraGetValidators, s.handleDoraValidators),
		bindHandler(operations.DoraGetSlot, func(w http.ResponseWriter, r *http.Request) {
			s.handleDoraDataGetPassthrough(w, r, "slot_or_hash", "/api/v1/slot/%s")
		}),
		bindHandler(operations.DoraGetEpoch, func(w http.ResponseWriter, r *http.Request) {
			s.handleDoraDataGetPassthrough(w, r, "epoch", "/api/v1/epoch/%s")
		}),
		bindHandler(operations.DoraLinkValidator, func(w http.ResponseWriter, r *http.Request) {
			s.handleDoraLink(w, r, "/validator/%s")
		}),
		bindHandler(operations.DoraLinkSlot, func(w http.ResponseWriter, r *http.Request) {
			s.handleDoraLink(w, r, "/slot/%s")
		}),
		bindHandler(operations.DoraLinkEpoch, func(w http.ResponseWriter, r *http.Request) {
			s.handleDoraLink(w, r, "/epoch/%s")
		}),
		bindHandler(operations.DoraLinkAddress, func(w http.ResponseWriter, r *http.Request) {
			s.handleDoraLink(w, r, "/address/%s")
		}),
		bindHandler(operations.DoraLinkBlock, func(w http.ResponseWriter, r *http.Request) {
			s.handleDoraLink(w, r, "/block/%s")
		}),
	}
}

func (s *service) handleDoraListNetworks(w http.ResponseWriter) {
	networks, err := s.doraNetworks()
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	items := make([]listItem, 0, len(networks))
	for name, baseURL := range networks {
		items = append(items, listItem{
			Name: name,
			URL:  baseURL,
			Type: "dora",
		})
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].Name < items[j].Name
	})

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{"networks": items},
	})
}

func (s *service) handleDoraBaseURL(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, status, err := s.doraBaseURL(req.Args)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{"base_url": baseURL},
	})
}

func (s *service) handleDoraNetworkOverview(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, status, err := s.doraBaseURL(req.Args)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	data, status, err := s.doraAPIGet(r.Context(), baseURL, "/api/v1/network/overview", nil)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	payload, err := doraDataObject(data, "network overview")
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}

	overview, ok := doraOverview(payload)
	if !ok {
		writeAPIError(
			w,
			http.StatusBadGateway,
			"Dora network overview is missing summary fields; upgrade Dora to a release whose /api/v1/network/overview includes them",
		)

		return
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: overview,
		Meta: map[string]any{"network": optionalStringArg(req.Args, "network")},
	})
}

func (s *service) handleDoraValidators(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, status, err := s.doraBaseURL(req.Args)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	params := url.Values{"limit": {fmt.Sprintf("%d", optionalIntArg(req.Args, "limit", 100))}}
	if statusFilter := optionalStringArg(req.Args, "status"); statusFilter != "" {
		params.Set("status", statusFilter)
	}

	body, contentType, status, err := s.doraAPIGetRaw(r.Context(), baseURL, "/api/v1/validators", params)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writePassthroughResponse(w, http.StatusOK, contentType, body)
}

func (s *service) doraGetValidator(ctx context.Context, args operations.DoraGetValidatorArgs) (operations.DoraValidator, error) {
	var validator operations.DoraValidator

	baseURL, status, err := s.doraNetworkURL(args.Network)
	if err != nil {
		return validator, operations.NewError(status, err.Error())
	}

	// Dora answers an unknown index with 200, status OK and an empty list, and
	// an unknown pubkey with 400 and an "ERROR: ... not found" status.
	body, _, status, err := s.doraAPIGetRaw(ctx, baseURL, "/api/v1/validator/"+url.PathEscape(args.IndexOrPubkey), nil)
	switch {
	case err == nil:
	case status == http.StatusBadRequest:
		body = []byte(err.Error())
	default:
		return validator, operations.NewError(status, err.Error())
	}

	var answer struct {
		Status string          `json:"status"`
		Data   json.RawMessage `json:"data"`
	}

	if err := json.Unmarshal(body, &answer); err != nil {
		return validator, operations.NewError(http.StatusBadGateway, fmt.Sprintf("invalid Dora JSON response: %v", err))
	}

	data := bytes.TrimSpace(answer.Data)
	notFound := bytes.Equal(data, []byte("[]")) || strings.HasSuffix(answer.Status, " not found")

	switch {
	case notFound:
		return validator, operations.NewError(http.StatusNotFound, fmt.Sprintf("Dora has no validator %s on %s", args.IndexOrPubkey, args.Network))
	case !strings.EqualFold(answer.Status, "OK"):
		return validator, operations.NewError(http.StatusBadGateway, "dora API error: "+answer.Status)
	}

	if err := json.Unmarshal(data, &validator); err != nil || validator.Pubkey == "" {
		return operations.DoraValidator{}, operations.NewError(http.StatusBadGateway, fmt.Sprintf("Dora answered with something other than one validator: %.200s", data))
	}

	return validator, nil
}

func (s *service) handleDoraDataGetPassthrough(
	w http.ResponseWriter,
	r *http.Request,
	argName, pathTemplate string,
) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, status, err := s.doraBaseURL(req.Args)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	identifier, err := requiredStringArg(req.Args, argName)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	body, contentType, status, err := s.doraAPIGetRaw(r.Context(), baseURL, fmt.Sprintf(pathTemplate, url.PathEscape(identifier)), nil)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writePassthroughResponse(w, http.StatusOK, contentType, body)
}

func (s *service) handleDoraLink(w http.ResponseWriter, r *http.Request, pathTemplate string) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, status, err := s.doraBaseURL(req.Args)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	identifier := ""
	for _, key := range []string{"index_or_pubkey", "slot_or_hash", "epoch", "address", "number_or_hash"} {
		if value := optionalStringArg(req.Args, key); value != "" {
			identifier = value
			break
		}
	}
	if identifier == "" {
		writeAPIError(w, http.StatusBadRequest, "identifier is required")
		return
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{"url": strings.TrimRight(baseURL, "/") + fmt.Sprintf(pathTemplate, url.PathEscape(identifier))},
		Meta: map[string]any{"network": optionalStringArg(req.Args, "network")},
	})
}

func (s *service) doraNetworks() (map[string]string, error) {
	if s.cartographoorClient == nil {
		return nil, fmt.Errorf("dora is unavailable")
	}

	networks := make(map[string]string)
	for name, network := range s.cartographoorClient.GetActiveNetworks() {
		if network.ServiceURLs != nil && network.ServiceURLs.Dora != "" {
			networks[name] = network.ServiceURLs.Dora
		}
	}

	return networks, nil
}

func (s *service) doraBaseURL(args map[string]any) (string, int, error) {
	network, err := requiredStringArg(args, "network")
	if err != nil {
		return "", http.StatusBadRequest, err
	}

	return s.doraNetworkURL(network)
}

func (s *service) doraNetworkURL(network string) (string, int, error) {
	networks, err := s.doraNetworks()
	if err != nil {
		return "", http.StatusServiceUnavailable, err
	}

	baseURL, ok := networks[network]
	if !ok {
		names := make([]string, 0, len(networks))
		for name := range networks {
			names = append(names, name)
		}
		sort.Strings(names)
		return "", http.StatusNotFound, fmt.Errorf("unknown network %q. Available: %v", network, names)
	}

	return baseURL, http.StatusOK, nil
}

func (s *service) doraAPIGet(
	ctx context.Context,
	baseURL, path string,
	params url.Values,
) (map[string]any, int, error) {
	body, _, status, err := s.doraAPIGetRaw(ctx, baseURL, path, params)
	if err != nil {
		return nil, status, err
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("invalid Dora JSON response: %w", err)
	}
	if status, ok := payload["status"].(string); ok && status != "" && !strings.EqualFold(status, "OK") {
		return nil, http.StatusBadGateway, fmt.Errorf("dora API error: %s", status)
	}

	return payload, http.StatusOK, nil
}

func (s *service) doraAPIGetRaw(
	ctx context.Context,
	baseURL, path string,
	params url.Values,
) ([]byte, string, int, error) {
	requestURL := strings.TrimRight(baseURL, "/") + path
	if len(params) > 0 {
		requestURL += "?" + params.Encode()
	}

	requestCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, "", http.StatusInternalServerError, fmt.Errorf("creating Dora request: %w", err)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, "", http.StatusBadGateway, fmt.Errorf("executing Dora request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", http.StatusBadGateway, fmt.Errorf("reading Dora response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", resp.StatusCode, fmt.Errorf("%s", strings.TrimSpace(string(body)))
	}

	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json"
	}

	return body, contentType, http.StatusOK, nil
}

func epochStartSlot(value any, slotsPerEpoch int64) any {
	switch epoch := value.(type) {
	case float64:
		if epoch != float64(int64(epoch)) {
			return value
		}
		return int64(epoch) * slotsPerEpoch
	case json.Number:
		if parsed, err := epoch.Int64(); err == nil {
			return parsed * slotsPerEpoch
		}
	case string:
		if parsed, err := strconv.ParseInt(epoch, 10, 64); err == nil {
			return parsed * slotsPerEpoch
		}
	}

	return value
}

func doraOverview(payload map[string]any) (map[string]any, bool) {
	if _, ok := numericValue(payload["current_epoch"]); !ok {
		return nil, false
	}

	overview := make(map[string]any, len(payload)+2)
	for key, value := range payload {
		overview[key] = value
	}

	slots := doraSlotsPerEpoch(payload)
	overview["current_epoch_start_slot"] = epochStartSlot(payload["current_epoch"], slots)

	if _, ok := numericValue(payload["finalized_epoch"]); ok {
		overview["finalized_epoch_start_slot"] = epochStartSlot(payload["finalized_epoch"], slots)
	}

	return overview, true
}

func doraSlotsPerEpoch(payload map[string]any) int64 {
	for _, key := range []string{"current_state", "metadata"} {
		section, ok := payload[key].(map[string]any)
		if !ok {
			continue
		}

		if value, ok := numericValue(section["slots_per_epoch"]); ok && value > 0 {
			return int64(value)
		}
	}

	return defaultSlotsPerEpoch
}

func doraDataObject(payload map[string]any, label string) (map[string]any, error) {
	data, ok := payload["data"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid Dora %s response: data is not an object", label)
	}

	return data, nil
}

func numericValue(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case json.Number:
		parsed, err := number.Float64()
		return parsed, err == nil
	case string:
		parsed, err := strconv.ParseFloat(number, 64)
		return parsed, err == nil
	}

	return 0, false
}
