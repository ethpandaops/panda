package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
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

type blockArchiveNetworksCache struct {
	mu        sync.Mutex
	networks  []operations.BlockArchiveNetwork
	fetchedAt time.Time
}

func (s *service) blockArchiveBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.BlockArchiveListNetworks, s.blockArchiveListNetworks),
		operations.Bind(operations.BlockArchiveDownloadSSZ, s.blockArchiveDownloadSSZ),
		operations.Bind(operations.BlockArchiveGetBlockJSON, s.blockArchiveGetBlockJSON),
		operations.Bind(operations.BlockArchiveLink, s.blockArchiveLink),
	}
}

func (s *service) blockArchiveListNetworks(ctx context.Context, args operations.BlockArchiveListNetworksArgs) (operations.BlockArchiveNetworks, error) {
	baseURL, status, err := s.blockArchiveBaseURL()
	if err != nil {
		return operations.BlockArchiveNetworks{}, operations.NewError(status, err.Error())
	}

	networks, err := s.blockArchiveNetworks(ctx, baseURL)
	if err != nil {
		return operations.BlockArchiveNetworks{}, operations.NewError(http.StatusBadGateway, err.Error())
	}

	if args.Active != nil {
		networks = slices.DeleteFunc(networks, func(n operations.BlockArchiveNetwork) bool { return n.Polling != *args.Active })
	}

	return operations.BlockArchiveNetworks{Networks: networks}, nil
}

func (s *service) blockArchiveDownloadSSZ(ctx context.Context, args operations.BlockArchiveBlockArgs) (operations.Media, error) {
	return s.blockArchiveBlock(ctx, args, "ssz", "application/octet-stream")
}

func (s *service) blockArchiveGetBlockJSON(ctx context.Context, args operations.BlockArchiveBlockArgs) (operations.Media, error) {
	return s.blockArchiveBlock(ctx, args, "json", "application/json")
}

func (s *service) blockArchiveBlock(ctx context.Context, args operations.BlockArchiveBlockArgs, extension, contentType string) (operations.Media, error) {
	baseURL, status, err := s.blockArchiveBaseURL()
	if err != nil {
		return operations.Media{}, operations.NewError(status, err.Error())
	}

	body, status, err := s.blockArchiveGetRaw(ctx, baseURL, blockArchiveBlockPath(args, extension), blockArchiveMaxBlockSize)
	if err != nil {
		return operations.Media{}, operations.NewError(status, err.Error())
	}

	return operations.Media{ContentType: contentType, Body: bytes.NewReader(body)}, nil
}

func (s *service) blockArchiveLink(_ context.Context, args operations.BlockArchiveBlockArgs) (operations.BlockArchiveBlockLink, error) {
	baseURL, status, err := s.blockArchiveBaseURL()
	if err != nil {
		return operations.BlockArchiveBlockLink{}, operations.NewError(status, err.Error())
	}

	return operations.BlockArchiveBlockLink{
		URL:         fmt.Sprintf("%s/%s/%d/", baseURL, args.Network, args.Slot),
		DownloadURL: baseURL + blockArchiveBlockPath(args, "ssz"),
	}, nil
}

func blockArchiveBlockPath(args operations.BlockArchiveBlockArgs, extension string) string {
	return fmt.Sprintf("/%s/%d/%s.%s", args.Network, args.Slot, strings.ToLower(args.BlockRoot), extension)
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

func (s *service) blockArchiveNetworks(ctx context.Context, baseURL string) ([]operations.BlockArchiveNetwork, error) {
	cache := s.blockArchiveCache()
	cache.mu.Lock()
	defer cache.mu.Unlock()

	if time.Since(cache.fetchedAt) < blockArchiveNetworksTTL && cache.networks != nil {
		return append([]operations.BlockArchiveNetwork(nil), cache.networks...), nil
	}

	body, _, err := s.blockArchiveGetRaw(ctx, baseURL, "/api/v1/networks", blockArchiveMaxMetaSize)
	if err != nil {
		if cache.networks != nil {
			s.log.WithError(err).WithField("fetched_at", cache.fetchedAt).
				Warn("Block archive networks fetch failed; serving stale cached list")

			return append([]operations.BlockArchiveNetwork(nil), cache.networks...), nil
		}

		return nil, err
	}

	payload, err := operations.DecodeResult[operations.BlockArchiveNetworks](body)
	if err != nil {
		return nil, fmt.Errorf("decoding block archive networks: %w", err)
	}

	cache.networks = append([]operations.BlockArchiveNetwork(nil), payload.Networks...)
	cache.fetchedAt = time.Now()

	return append([]operations.BlockArchiveNetwork(nil), cache.networks...), nil
}

func (s *service) blockArchiveGetRaw(ctx context.Context, baseURL, path string, maxBytes int64) ([]byte, int, error) {
	requestURL := strings.TrimRight(baseURL, "/") + path

	requestCtx, cancel := context.WithTimeout(ctx, blockArchiveHTTPTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("creating block archive request: %w", err)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("executing block archive request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	reader := io.Reader(resp.Body)
	if maxBytes > 0 {
		reader = io.LimitReader(resp.Body, maxBytes+1)
	}

	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("reading block archive response: %w", err)
	}

	if maxBytes > 0 && int64(len(body)) > maxBytes {
		return nil, http.StatusBadGateway, fmt.Errorf("block archive response exceeded %d bytes", maxBytes)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("%s", strings.TrimSpace(string(body)))
	}

	return body, http.StatusOK, nil
}

func (s *service) blockArchiveCache() *blockArchiveNetworksCache {
	s.blockArchiveCacheOnce.Do(func() {
		s.blockArchiveNetworksCacheInst = &blockArchiveNetworksCache{}
	})

	return s.blockArchiveNetworksCacheInst
}
