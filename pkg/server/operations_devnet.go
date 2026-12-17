package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/ethpandaops/cartographoor/pkg/discovery"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

var devnetMethods = map[string]struct{}{
	http.MethodGet: {}, http.MethodPost: {}, http.MethodPut: {}, http.MethodPatch: {}, http.MethodDelete: {},
}

func (s *service) devnetBindings() []operations.Binding {
	bindings := []operations.Binding{
		operations.Bind(operations.DevnetListNetworks, s.devnetListNetworks),
		operations.Bind(operations.DevnetRequest, s.devnetRequest),
		operations.Bind(operations.DevnetToken, s.devnetToken),
	}

	for _, op := range devnet.Operations() {
		bindings = append(bindings, op.Bind(s.relayDevnetService))
	}

	return bindings
}

func devnetServiceOperations() []catalogOperation {
	ops := make([]catalogOperation, 0, len(devnet.Operations()))
	for _, op := range devnet.Operations() {
		ops = append(ops, catalogEntry(op.Definition, op.Args...))
	}

	return ops
}

func (s *service) relayDevnetService(ctx context.Context, network, service string, built serviceapi.Request) (operations.Media, error) {
	apiPath, err := devnetAPIPath(built.Path)
	if err != nil {
		return operations.Media{}, operations.NewError(http.StatusBadRequest, err.Error())
	}

	return s.relayDevnet(ctx, devnetRequest{
		network: network, service: service, method: built.Method, path: apiPath, query: built.Query, body: built.Body,
	})
}

func devnetServiceURL(network discovery.Network, service string) string {
	if network.ServiceURLs == nil {
		return ""
	}

	switch service {
	case "spamoor":
		return network.ServiceURLs.Spamoor
	case "assertoor":
		return network.ServiceURLs.Assertoor
	case "upgradoor":
		return network.ServiceURLs.Upgradoor
	default:
		return ""
	}
}

func (s *service) relayedDevnetServices(ctx context.Context) map[string]string {
	if s.proxyService == nil {
		return nil
	}

	view, err := s.view(ctx)
	if err != nil {
		s.log.WithError(err).Debug("Listing relayed devnet services failed")

		return nil
	}

	relayed := make(map[string]string, len(handlers.DevnetServiceNames))
	for _, info := range view.ofType("devnet") {
		relayed[info.Name] = info.Metadata["domain_suffix"]
	}

	return relayed
}

func (s *service) devnetListNetworks(ctx context.Context, _ operations.DevnetListNetworksArgs) (operations.DevnetNetworks, error) {
	if s.cartographoorClient == nil {
		return operations.DevnetNetworks{}, operations.NewError(http.StatusServiceUnavailable, "devnet network discovery is unavailable")
	}

	relayed := s.relayedDevnetServices(ctx)

	result := operations.DevnetNetworks{Networks: []operations.DevnetNetwork{}}
	for name, network := range s.cartographoorClient.GetActiveNetworks() {
		services := make(map[string]operations.DevnetService, len(handlers.DevnetServiceNames))
		for _, service := range handlers.DevnetServiceNames {
			if serviceURL := devnetServiceURL(network, service); serviceURL != "" {
				_, writable := relayed[service]
				services[service] = operations.DevnetService{URL: serviceURL, Relayed: writable}
			}
		}

		if len(services) > 0 {
			result.Networks = append(result.Networks, operations.DevnetNetwork{Name: name, Services: services})
		}
	}

	sort.Slice(result.Networks, func(i, j int) bool { return result.Networks[i].Name < result.Networks[j].Name })

	return result, nil
}

func devnetLabel(serviceURL, service, suffix string) (string, error) {
	parsed, err := url.Parse(serviceURL)
	if err != nil {
		return "", fmt.Errorf("invalid %s URL %q: %w", service, serviceURL, err)
	}

	if parsed.Scheme != "https" || (parsed.Path != "" && parsed.Path != "/") || parsed.Port() != "" {
		return "", fmt.Errorf("%s URL %q is not a bare https://%s.<devnet>.%s origin", service, serviceURL, service, suffix)
	}

	label := strings.TrimSuffix(strings.TrimPrefix(parsed.Hostname(), service+"."), "."+suffix)
	if parsed.Hostname() != fmt.Sprintf("%s.%s.%s", service, label, suffix) || !ethnodeSegmentPattern.MatchString(label) {
		return "", fmt.Errorf("%s URL %q is not of the form https://%s.<devnet>.%s", service, serviceURL, service, suffix)
	}

	return label, nil
}

func devnetAPIPath(apiPath string) (string, error) {
	if !strings.HasPrefix(apiPath, "/api/") || strings.ContainsAny(apiPath, "?#") ||
		strings.TrimSuffix(apiPath, "/") != path.Clean(apiPath) {
		return "", fmt.Errorf("path must be a canonical /api/... path without a query string (pass query params via query); got %q", apiPath)
	}

	if serviceapi.StreamingPath(apiPath) {
		return "", fmt.Errorf("streaming endpoint %q is not supported through the relay; poll the non-streaming endpoint instead", apiPath)
	}

	return apiPath, nil
}

type devnetRequest struct {
	network, service, method, path string
	query                          url.Values
	body                           []byte
}

func (s *service) devnetRequest(ctx context.Context, args operations.DevnetRequestArgs) (operations.Media, error) {
	req := devnetRequest{network: args.Network, service: args.Service, method: strings.ToUpper(args.Method), query: url.Values{}}
	if req.method == "" {
		req.method = http.MethodGet
	}

	if _, ok := devnetMethods[req.method]; !ok {
		return operations.Media{}, operations.NewError(http.StatusBadRequest, fmt.Sprintf("unsupported method %q: use GET, POST, PUT, PATCH, or DELETE", args.Method))
	}

	var err error
	if req.path, err = devnetAPIPath(args.Path); err != nil {
		return operations.Media{}, operations.NewError(http.StatusBadRequest, err.Error())
	}

	for key, value := range args.Query {
		req.query.Set(key, fmt.Sprint(value))
	}

	if args.Body != nil {
		if req.body, err = json.Marshal(args.Body); err != nil {
			return operations.Media{}, operations.NewError(http.StatusBadRequest, "encoding body: "+err.Error())
		}
	}

	return s.relayDevnet(ctx, req)
}

func (s *service) relayDevnet(ctx context.Context, req devnetRequest) (operations.Media, error) {
	suffix, relayed := s.relayedDevnetServices(ctx)[req.service]
	if !relayed {
		return operations.Media{}, operations.NewError(http.StatusForbidden, fmt.Sprintf(
			"devnet service %q is not available through the proxy: it is not configured under devnet_services, or your account is not in its allowed_orgs. "+
				"Public endpoints are reachable at the service URL that panda devnets services lists", req.service))
	}

	if s.cartographoorClient == nil {
		return operations.Media{}, operations.NewError(http.StatusServiceUnavailable, "devnet network discovery is unavailable")
	}

	network, ok := s.cartographoorClient.GetNetwork(req.network)
	if !ok {
		return operations.Media{}, operations.NewError(http.StatusNotFound, fmt.Sprintf("unknown network %q; list devnets with panda devnets services", req.network))
	}

	serviceURL := devnetServiceURL(network, req.service)
	if serviceURL == "" {
		return operations.Media{}, operations.NewError(http.StatusNotFound, fmt.Sprintf("network %q has no %s service", req.network, req.service))
	}

	label, err := devnetLabel(serviceURL, req.service, suffix)
	if err != nil {
		return operations.Media{}, operations.NewError(http.StatusBadGateway, err.Error())
	}

	requestPath := fmt.Sprintf("/devnet/%s/%s%s", req.service, label, req.path)
	if len(req.query) > 0 {
		requestPath += "?" + req.query.Encode()
	}

	headers := http.Header{handlers.DatasourceHeader: []string{req.service}}

	var body io.Reader
	if req.body != nil {
		body = bytes.NewReader(req.body)
		headers.Set("Content-Type", "application/json")
	}

	data, status, respHeaders, err := s.proxyDatasourceRequest(ctx, "devnet", req.service, req.method, requestPath, body, headers)
	if err != nil {
		return operations.Media{}, operations.NewError(status, err.Error())
	}

	if status < 200 || status >= 300 {
		return operations.Media{}, operations.NewError(status, devnetErrorMessage(req.service, status, data, respHeaders))
	}

	return operations.Media{Status: status, ContentType: respHeaders.Get("Content-Type"), Body: bytes.NewReader(data)}, nil
}

func devnetTokenError(status int, message string) *operations.Error {
	failed := operations.NewError(status, message)
	failed.Header = http.Header{"Cache-Control": []string{"no-store"}}

	return failed
}

func (s *service) devnetToken(ctx context.Context, args operations.DevnetTokenArgs) (operations.MintedDevnetToken, error) {
	if _, err := s.view(ctx); err != nil {
		return operations.MintedDevnetToken{}, devnetTokenError(http.StatusBadGateway, err.Error())
	}

	suffix, available := s.relayedDevnetServices(ctx)[handlers.DevnetTokenRoute]
	if !available {
		return operations.MintedDevnetToken{}, devnetTokenError(http.StatusForbidden, "no proxy mints devnet tokens for you: none has a devnet identity exchange, "+
			`or no authorization policy grants you Feature::"devnet-token"`)
	}

	if s.cartographoorClient == nil {
		return operations.MintedDevnetToken{}, devnetTokenError(http.StatusServiceUnavailable, "devnet network discovery is unavailable")
	}

	network, ok := s.cartographoorClient.GetNetwork(args.Network)
	if !ok || network.Status != "active" {
		return operations.MintedDevnetToken{}, devnetTokenError(http.StatusNotFound, fmt.Sprintf("no active devnet %q; list devnets with panda devnets services", args.Network))
	}

	label, err := devnetAuthLabel(network, suffix)
	if err != nil {
		return operations.MintedDevnetToken{}, devnetTokenError(http.StatusNotFound, fmt.Sprintf("network %q: %v", args.Network, err))
	}

	data, status, _, err := s.proxyDatasourceRequest(ctx, "devnet", handlers.DevnetTokenRoute,
		http.MethodPost, "/devnet/"+handlers.DevnetTokenRoute+"/"+label, nil, nil)
	if err != nil || status != http.StatusOK {
		message := strings.TrimSpace(string(data))

		switch {
		case err != nil:
			message = err.Error()
		case status < http.StatusBadRequest:
			message = fmt.Sprintf("the proxy answered devnet.token with HTTP %d and no token", status)
		case status == http.StatusForbidden && strings.HasPrefix(message, "forbidden: insufficient org membership"):
			message = `no authorization policy on the proxy grants you Feature::"devnet-token"`
		}

		if status < http.StatusBadRequest {
			status = http.StatusBadGateway
		}

		return operations.MintedDevnetToken{}, devnetTokenError(status, message)
	}

	var minted handlers.DevnetToken
	if err := json.Unmarshal(data, &minted); err != nil || !handlers.IsBearerToken(minted.Token) || !minted.ExpiresAt.After(time.Now()) {
		return operations.MintedDevnetToken{}, devnetTokenError(http.StatusBadGateway, "the proxy answered devnet.token without a token")
	}

	return operations.MintedDevnetToken{Network: args.Network, Token: minted.Token, User: minted.User, ExpiresAt: minted.ExpiresAt}, nil
}

func devnetAuthLabel(network discovery.Network, suffix string) (string, error) {
	var label string

	for _, service := range handlers.DevnetServiceNames {
		serviceURL := devnetServiceURL(network, service)
		if serviceURL == "" {
			continue
		}

		serviceLabel, err := devnetLabel(serviceURL, service, suffix)
		if err != nil {
			return "", err
		}

		if label != "" && serviceLabel != label {
			return "", fmt.Errorf("its services run under two devnet names, %s and %s", label, serviceLabel)
		}

		label = serviceLabel
	}

	if label == "" {
		return "", fmt.Errorf("it lists no %s URL to find its authenticatoor by", strings.Join(handlers.DevnetServiceNames, ", "))
	}

	return label, nil
}

func devnetErrorMessage(service string, status int, body []byte, header http.Header) string {
	message := strings.TrimSpace(string(body))
	identity := header.Get(handlers.DevnetIdentityHeader)

	switch {
	case status == http.StatusForbidden && strings.HasPrefix(message, "forbidden: insufficient org membership"):
		return fmt.Sprintf("%s: your account is not in the allowed_orgs for the %s relay", message, service)
	case status == http.StatusUnauthorized && identity == "anonymous":
		return fmt.Sprintf("%s requires a devnet identity for this endpoint (HTTP 401: %s), and the request ran anonymously: %s",
			service, message, header.Get(handlers.DevnetIdentityReasonHeader))
	case status == http.StatusUnauthorized:
		return fmt.Sprintf("%s rejected the devnet token minted for %s (HTTP 401: %s); the relay mints a fresh one on the next request",
			service, identity, message)
	default:
		return message
	}
}
