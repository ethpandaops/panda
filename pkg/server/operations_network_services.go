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

	cbtmodule "github.com/ethpandaops/panda/modules/cbt"
	"github.com/ethpandaops/panda/pkg/operations"
)

const serviceMaxResponseSize = 16 * 1024 * 1024

type networkService struct {
	name string
	url  func(network string, urls *discovery.ServiceURLs) string
}

var (
	doraService    = networkService{name: "Dora", url: serviceURL(func(u *discovery.ServiceURLs) string { return u.Dora })}
	forkyService   = networkService{name: "Forky", url: serviceURL(func(u *discovery.ServiceURLs) string { return u.Forky })}
	tracoorService = networkService{name: "Tracoor", url: serviceURL(func(u *discovery.ServiceURLs) string { return u.Tracoor })}
	cbtService     = networkService{name: "CBT", url: func(network string, _ *discovery.ServiceURLs) string { return cbtmodule.NetworkBaseURL(network) }}
)

func serviceURL(field func(*discovery.ServiceURLs) string) func(string, *discovery.ServiceURLs) string {
	return func(_ string, urls *discovery.ServiceURLs) string {
		if urls == nil {
			return ""
		}

		return field(urls)
	}
}

func (s *service) serviceNetworks(svc networkService) (map[string]string, error) {
	if s.cartographoorClient == nil {
		return nil, operations.NewError(http.StatusServiceUnavailable, strings.ToLower(svc.name)+" is unavailable")
	}

	networks := make(map[string]string)

	for name, network := range s.cartographoorClient.GetActiveNetworks() {
		if url := svc.url(name, network.ServiceURLs); url != "" {
			networks[name] = url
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

	body, err := io.ReadAll(io.LimitReader(resp.Body, serviceMaxResponseSize+1))
	if err != nil {
		return nil, operations.NewError(http.StatusBadGateway, fmt.Sprintf("reading %s response: %v", svc.name, err))
	}

	if len(body) > serviceMaxResponseSize {
		return nil, operations.NewError(http.StatusBadGateway, fmt.Sprintf("%s answered with more than %d bytes", svc.name, serviceMaxResponseSize))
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
