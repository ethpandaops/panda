package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	blockarchive "github.com/ethpandaops/panda/modules/block_archive"
	"github.com/ethpandaops/panda/pkg/operations"
)

const (
	blockArchiveNetworksTTL  = 5 * time.Minute
	blockArchiveHTTPTimeout  = 30 * time.Second
	blockArchiveMaxBlockSize = 50 * 1024 * 1024
	blockArchiveMaxMetaSize  = 1 * 1024 * 1024
)

type blockArchiveNetwork struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Source     string `json:"source"`
	TracoorURL string `json:"tracoor_url,omitempty"`
	ChainID    *int64 `json:"chain_id,omitempty"`
	Polling    bool   `json:"polling"`
}

type blockArchiveNetworksCache struct {
	mu        sync.Mutex
	networks  []blockArchiveNetwork
	fetchedAt time.Time
}

func (s *service) blockArchiveBindings() []operations.Binding {
	return []operations.Binding{
		bindHandler(operations.BlockArchiveListNetworks, s.handleBlockArchiveListNetworks),
		bindHandler(operations.BlockArchiveGetBaseURL, func(w http.ResponseWriter, _ *http.Request) {
			s.handleBlockArchiveBaseURL(w)
		}),
		bindHandler(operations.BlockArchiveDownloadSSZ, s.handleBlockArchiveDownloadSSZ),
		bindHandler(operations.BlockArchiveGetBlockJSON, s.handleBlockArchiveBlockJSON),
		bindHandler(operations.BlockArchiveLink, s.handleBlockArchiveLink),
	}
}

func (s *service) handleBlockArchiveListNetworks(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	activeFilter, err := optionalBoolArg(req.Args, "active")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, status, err := s.blockArchiveBaseURL()
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	networks, err := s.blockArchiveNetworks(r.Context(), baseURL)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}

	if activeFilter != nil {
		filtered := make([]blockArchiveNetwork, 0, len(networks))
		for _, n := range networks {
			if n.Polling == *activeFilter {
				filtered = append(filtered, n)
			}
		}
		networks = filtered
	}

	items := make([]listItem, 0, len(networks))
	for _, n := range networks {
		items = append(items, n.listItem())
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{"networks": items},
	})
}

func (n blockArchiveNetwork) listItem() listItem {
	extra := map[string]any{
		"status":  n.Status,
		"source":  n.Source,
		"polling": n.Polling,
	}
	if n.ChainID != nil {
		extra["chain_id"] = *n.ChainID
	}

	return listItem{
		Name:  n.Name,
		URL:   n.TracoorURL,
		Type:  "block_archive",
		Extra: extra,
	}
}

func (s *service) handleBlockArchiveBaseURL(w http.ResponseWriter) {
	baseURL, status, err := s.blockArchiveBaseURL()
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{"base_url": baseURL},
	})
}

func (s *service) handleBlockArchiveDownloadSSZ(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, network, slot, blockRoot, status, err := s.blockArchiveParams(req.Args)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	path := fmt.Sprintf("/%s/%d/%s.ssz", network, slot, blockRoot)
	body, _, status, err := s.blockArchiveGetRaw(r.Context(), baseURL, path, blockArchiveMaxBlockSize)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writePassthroughResponse(w, http.StatusOK, "application/octet-stream", body)
}

func (s *service) handleBlockArchiveBlockJSON(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, network, slot, blockRoot, status, err := s.blockArchiveParams(req.Args)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	path := fmt.Sprintf("/%s/%d/%s.json", network, slot, blockRoot)
	body, _, status, err := s.blockArchiveGetRaw(r.Context(), baseURL, path, blockArchiveMaxBlockSize)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	writePassthroughResponse(w, http.StatusOK, "application/json", body)
}

func (s *service) handleBlockArchiveLink(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOperationRequest(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	baseURL, network, slot, blockRoot, status, err := s.blockArchiveParams(req.Args)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	url := fmt.Sprintf("%s/%s/%d/", strings.TrimRight(baseURL, "/"), network, slot)

	writeOperationResponse(s.log, w, http.StatusOK, operations.Response{
		Kind: operations.ResultKindObject,
		Data: map[string]any{
			"url":          url,
			"download_url": fmt.Sprintf("%s/%s/%d/%s.ssz", strings.TrimRight(baseURL, "/"), network, slot, blockRoot),
		},
		Meta: map[string]any{"network": network},
	})
}

func (s *service) blockArchiveBaseURL() (string, int, error) {
	if s.moduleRegistry == nil {
		return "", http.StatusServiceUnavailable, errors.New("block archive is unavailable")
	}

	ext := s.moduleRegistry.Get("block_archive")
	if ext == nil {
		return "", http.StatusServiceUnavailable, errors.New("block archive module is not initialized")
	}

	mod, ok := ext.(*blockarchive.Module)
	if !ok {
		return "", http.StatusServiceUnavailable, errors.New("block archive is not enabled")
	}

	baseURL := strings.TrimRight(mod.URL(), "/")
	if baseURL == "" {
		return "", http.StatusServiceUnavailable, errors.New("block archive URL is not configured")
	}

	return baseURL, http.StatusOK, nil
}

func (s *service) blockArchiveParams(args map[string]any) (string, string, int64, string, int, error) {
	baseURL, status, err := s.blockArchiveBaseURL()
	if err != nil {
		return "", "", 0, "", status, err
	}

	network, err := requiredStringArg(args, "network")
	if err != nil {
		return "", "", 0, "", http.StatusBadRequest, err
	}

	if !isSafeNetworkName(network) {
		return "", "", 0, "", http.StatusBadRequest, fmt.Errorf("invalid network name %q", network)
	}

	slot, err := requiredSlotArg(args, "slot")
	if err != nil {
		return "", "", 0, "", http.StatusBadRequest, err
	}

	blockRoot, err := requiredStringArg(args, "block_root")
	if err != nil {
		return "", "", 0, "", http.StatusBadRequest, err
	}

	blockRoot = strings.ToLower(blockRoot)
	if !isBlockRoot(blockRoot) {
		return "", "", 0, "", http.StatusBadRequest, fmt.Errorf("invalid block_root %q (want 0x + 64 hex chars)", blockRoot)
	}

	return baseURL, network, slot, blockRoot, http.StatusOK, nil
}

func (s *service) blockArchiveNetworks(ctx context.Context, baseURL string) ([]blockArchiveNetwork, error) {
	cache := s.blockArchiveCache()
	cache.mu.Lock()
	defer cache.mu.Unlock()

	if time.Since(cache.fetchedAt) < blockArchiveNetworksTTL && cache.networks != nil {
		return append([]blockArchiveNetwork(nil), cache.networks...), nil
	}

	body, _, _, err := s.blockArchiveGetRaw(ctx, baseURL, "/api/v1/networks", blockArchiveMaxMetaSize)
	if err != nil {
		if cache.networks != nil {
			s.log.WithError(err).WithField("fetched_at", cache.fetchedAt).
				Warn("Block archive networks fetch failed; serving stale cached list")

			return append([]blockArchiveNetwork(nil), cache.networks...), nil
		}

		return nil, err
	}

	var payload struct {
		Networks []blockArchiveNetwork `json:"networks"`
	}

	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decoding block archive networks: %w", err)
	}

	cache.networks = append([]blockArchiveNetwork(nil), payload.Networks...)
	cache.fetchedAt = time.Now()

	return append([]blockArchiveNetwork(nil), cache.networks...), nil
}

func (s *service) blockArchiveGetRaw(ctx context.Context, baseURL, path string, maxBytes int64) ([]byte, string, int, error) {
	requestURL := strings.TrimRight(baseURL, "/") + path

	requestCtx, cancel := context.WithTimeout(ctx, blockArchiveHTTPTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, "", http.StatusInternalServerError, fmt.Errorf("creating block archive request: %w", err)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, "", http.StatusBadGateway, fmt.Errorf("executing block archive request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	reader := io.Reader(resp.Body)
	if maxBytes > 0 {
		reader = io.LimitReader(resp.Body, maxBytes+1)
	}

	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, "", http.StatusBadGateway, fmt.Errorf("reading block archive response: %w", err)
	}

	if maxBytes > 0 && int64(len(body)) > maxBytes {
		return nil, "", http.StatusBadGateway, fmt.Errorf("block archive response exceeded %d bytes", maxBytes)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", resp.StatusCode, fmt.Errorf("%s", strings.TrimSpace(string(body)))
	}

	return body, resp.Header.Get("Content-Type"), http.StatusOK, nil
}

func (s *service) blockArchiveCache() *blockArchiveNetworksCache {
	s.blockArchiveCacheOnce.Do(func() {
		s.blockArchiveNetworksCacheInst = &blockArchiveNetworksCache{}
	})

	return s.blockArchiveNetworksCacheInst
}

func requiredSlotArg(args map[string]any, key string) (int64, error) {
	parsed, err := parseInt64Arg(args[key], key)
	if err != nil {
		return 0, err
	}

	if parsed < 0 {
		return 0, fmt.Errorf("%s must be non-negative", key)
	}

	return parsed, nil
}

func isSafeNetworkName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}

	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '-' || r == '_':
		default:
			return false
		}
	}

	return true
}

func isBlockRoot(value string) bool {
	if len(value) != 66 || !strings.HasPrefix(value, "0x") {
		return false
	}

	for _, r := range value[2:] {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		case r >= 'A' && r <= 'F':
		default:
			return false
		}
	}

	return true
}
