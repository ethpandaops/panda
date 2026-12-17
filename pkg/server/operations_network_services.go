package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ethpandaops/cartographoor/pkg/discovery"

	"github.com/ethpandaops/panda/pkg/operations"
)

type networkService struct {
	name string
	url  func(*discovery.ServiceURLs) string
}

var (
	doraService    = networkService{name: "Dora", url: func(u *discovery.ServiceURLs) string { return u.Dora }}
	forkyService   = networkService{name: "Forky", url: func(u *discovery.ServiceURLs) string { return u.Forky }}
	tracoorService = networkService{name: "Tracoor", url: func(u *discovery.ServiceURLs) string { return u.Tracoor }}
)

func (s *service) serviceNetworks(svc networkService) (map[string]string, error) {
	if s.cartographoorClient == nil {
		return nil, operations.NewError(http.StatusServiceUnavailable, strings.ToLower(svc.name)+" is unavailable")
	}

	networks := make(map[string]string)

	for name, network := range s.cartographoorClient.GetActiveNetworks() {
		if network.ServiceURLs != nil && svc.url(network.ServiceURLs) != "" {
			networks[name] = svc.url(network.ServiceURLs)
		}
	}

	return networks, nil
}

func (s *service) listServiceNetworks(svc networkService) (operations.ServiceNetworks, error) {
	networks, err := s.serviceNetworks(svc)
	if err != nil {
		return operations.ServiceNetworks{}, err
	}

	list := operations.ServiceNetworks{Networks: make([]operations.ServiceNetwork, 0, len(networks))}

	for _, name := range slices.Sorted(maps.Keys(networks)) {
		list.Networks = append(list.Networks, operations.ServiceNetwork{Name: name, URL: networks[name]})
	}

	return list, nil
}

func (s *service) serviceNetworkURL(svc networkService, network string) (string, error) {
	networks, err := s.serviceNetworks(svc)
	if err != nil {
		return "", err
	}

	baseURL, ok := networks[network]
	if !ok {
		return "", operations.NewError(http.StatusNotFound, fmt.Sprintf("unknown network %q. Available: %v", network, slices.Sorted(maps.Keys(networks))))
	}

	return strings.TrimRight(baseURL, "/"), nil
}

func (s *service) serviceLink(svc networkService, network, path string) (operations.Link, error) {
	baseURL, err := s.serviceNetworkURL(svc, network)
	if err != nil {
		return operations.Link{}, err
	}

	return operations.Link{URL: baseURL + path}, nil
}

func (s *service) serviceRequest(ctx context.Context, svc networkService, network, method, path string, query url.Values, payload any) ([]byte, error) {
	baseURL, err := s.serviceNetworkURL(svc, network)
	if err != nil {
		return nil, err
	}

	requestURL := baseURL + path
	if len(query) > 0 {
		requestURL += "?" + query.Encode()
	}

	var requestBody io.Reader

	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("encoding %s request: %w", svc.name, err)
		}

		requestBody = bytes.NewReader(encoded)
	}

	requestCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(requestCtx, method, requestURL, requestBody)
	if err != nil {
		return nil, fmt.Errorf("creating %s request: %w", svc.name, err)
	}

	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, operations.NewError(http.StatusBadGateway, fmt.Sprintf("executing %s request: %v", svc.name, err))
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, operations.NewError(http.StatusBadGateway, fmt.Sprintf("reading %s response: %v", svc.name, err))
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, operations.NewError(resp.StatusCode, strings.TrimSpace(string(body)))
	}

	return body, nil
}

func decodeServiceAnswer[R any](svc networkService, data []byte) (R, error) {
	result, err := operations.DecodeResult[R](data)
	if err != nil {
		return result, operations.NewError(http.StatusBadGateway, fmt.Sprintf("unexpected %s answer: %v", svc.name, err))
	}

	return result, nil
}
