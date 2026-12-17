package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	cbtmodule "github.com/ethpandaops/panda/modules/cbt"
	"github.com/ethpandaops/panda/pkg/operations"
)

func (s *service) cbtBindings() []operations.Binding {
	return []operations.Binding{
		bindHandler(operations.CBTListNetworks, func(w http.ResponseWriter, _ *http.Request) {
			s.handleCBTListNetworks(w)
		}),
		bindHandler(operations.CBTListModels, func(w http.ResponseWriter, r *http.Request) {
			s.handleCBTPassthrough(w, r, "/api/v1/models", "type", "database", "search")
		}),
		bindHandler(operations.CBTListExternalModels, func(w http.ResponseWriter, r *http.Request) {
			s.handleCBTPassthrough(w, r, "/api/v1/models/external", "database")
		}),
		bindHandler(operations.CBTGetExternalModel, func(w http.ResponseWriter, r *http.Request) {
			s.handleCBTIDPassthrough(w, r, "/api/v1/models/external/%s")
		}),
		bindHandler(operations.CBTGetExternalBounds, func(w http.ResponseWriter, r *http.Request) {
			s.handleCBTOptionalIDPassthrough(w, r, "/api/v1/models/external/bounds", "/api/v1/models/external/%s/bounds")
		}),
		bindHandler(operations.CBTListTransformations, func(w http.ResponseWriter, r *http.Request) {
			s.handleCBTPassthrough(w, r, "/api/v1/models/transformations", "database", "type", "status")
		}),
		bindHandler(operations.CBTGetTransformation, func(w http.ResponseWriter, r *http.Request) {
			s.handleCBTIDPassthrough(w, r, "/api/v1/models/transformations/%s")
		}),
		bindHandler(operations.CBTGetTransformationCoverage, func(w http.ResponseWriter, r *http.Request) {
			s.handleCBTOptionalIDPassthrough(w, r, "/api/v1/models/transformations/coverage", "/api/v1/models/transformations/%s/coverage", "database")
		}),
		bindHandler(operations.CBTDebugCoverage, s.handleCBTCoverageDebug),
		bindHandler(operations.CBTGetScheduledRuns, func(w http.ResponseWriter, r *http.Request) {
			s.handleCBTOptionalIDPassthrough(w, r, "/api/v1/models/transformations/runs", "/api/v1/models/transformations/%s/runs", "database")
		}),
		bindHandler(operations.CBTGetIntervalTypes, func(w http.ResponseWriter, r *http.Request) {
			s.handleCBTPassthrough(w, r, "/api/v1/interval/types")
		}),
		bindHandler(operations.CBTLinkModel, s.handleCBTLinkModel),
	}
}

func (s *service) handleCBTListNetworks(w http.ResponseWriter) {
	networks, err := s.cbtNetworks()
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	items := make([]listItem, 0, len(networks))
	for name, baseURL := range networks {
		items = append(items, listItem{
			Name: name,
			URL:  baseURL,
			Type: "cbt",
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

func (s *service) handleCBTPassthrough(
	w http.ResponseWriter,
	r *http.Request,
	path string,
	optionalParams ...string,
) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, status, err := s.cbtBaseURL(req.Args)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	params := url.Values{}
	for _, param := range optionalParams {
		if value := optionalStringArg(req.Args, param); value != "" {
			params.Set(param, value)
		}
	}

	body, contentType, status, err := s.cbtAPIGetRaw(r.Context(), baseURL, path, params)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writePassthroughResponse(w, http.StatusOK, contentType, body)
}

func (s *service) handleCBTIDPassthrough(
	w http.ResponseWriter,
	r *http.Request,
	pathTemplate string,
) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, status, err := s.cbtBaseURL(req.Args)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	id, err := requiredStringArg(req.Args, "id")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	body, contentType, status, err := s.cbtAPIGetRaw(r.Context(), baseURL, fmt.Sprintf(pathTemplate, url.PathEscape(id)), nil)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writePassthroughResponse(w, http.StatusOK, contentType, body)
}

func (s *service) handleCBTOptionalIDPassthrough(
	w http.ResponseWriter,
	r *http.Request,
	allPath, idPathTemplate string,
	listParams ...string,
) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, status, err := s.cbtBaseURL(req.Args)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	path := allPath
	params := url.Values{}

	if id := optionalStringArg(req.Args, "id"); id != "" {
		path = fmt.Sprintf(idPathTemplate, url.PathEscape(id))
	} else {
		for _, param := range listParams {
			if value := optionalStringArg(req.Args, param); value != "" {
				params.Set(param, value)
			}
		}
	}

	body, contentType, status, err := s.cbtAPIGetRaw(r.Context(), baseURL, path, params)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writePassthroughResponse(w, http.StatusOK, contentType, body)
}

func (s *service) handleCBTCoverageDebug(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, status, err := s.cbtBaseURL(req.Args)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	id, err := requiredStringArg(req.Args, "id")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	position, err := parseInt64Arg(req.Args["position"], "position")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	path := fmt.Sprintf("/api/v1/models/transformations/%s/coverage/%d", url.PathEscape(id), position)

	body, contentType, status, err := s.cbtAPIGetRaw(r.Context(), baseURL, path, nil)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writePassthroughResponse(w, http.StatusOK, contentType, body)
}

func (s *service) handleCBTLinkModel(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, status, err := s.cbtBaseURL(req.Args)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	id, err := requiredStringArg(req.Args, "id")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	parts := strings.SplitN(id, ".", 2)

	var linkPath string
	if len(parts) == 2 {
		linkPath = fmt.Sprintf("/models/%s/%s", url.PathEscape(parts[0]), url.PathEscape(parts[1]))
	} else {
		linkPath = fmt.Sprintf("/models/%s", url.PathEscape(id))
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{"url": strings.TrimRight(baseURL, "/") + linkPath},
		Meta: map[string]any{"network": optionalStringArg(req.Args, "network")},
	})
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

func (s *service) cbtBaseURL(args map[string]any) (string, int, error) {
	network, err := requiredStringArg(args, "network")
	if err != nil {
		return "", http.StatusBadRequest, err
	}

	networks, err := s.cbtNetworks()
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

func (s *service) cbtAPIGetRaw(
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
		return nil, "", http.StatusInternalServerError, fmt.Errorf("creating CBT request: %w", err)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, "", http.StatusBadGateway, fmt.Errorf("executing CBT request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", http.StatusBadGateway, fmt.Errorf("reading CBT response: %w", err)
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
