package hosted

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/proxy"
)

// Permissions are what a person granted an agent connection.
type Permissions = grant.Permissions

func delegated(p Permissions) proxy.DelegatedPermissions {
	return proxy.DelegatedPermissions{
		AllData:     p.AllData,
		Datasources: p.Datasources,
		Workflows:   p.Workflows,
		Features:    p.Features,
	}
}

func grantable(access proxy.AccessResponse, requested Permissions) Permissions {
	out := Permissions{AllData: requested.AllData}

	for _, ds := range access.Datasources {
		if slices.Contains(requested.Datasources, ds.ID) {
			out.Datasources = append(out.Datasources, ds.ID)
		}
	}

	for _, w := range access.Workflows {
		if slices.Contains(requested.Workflows, w.ID) {
			out.Workflows = append(out.Workflows, w.ID)
		}
	}

	for _, f := range access.Features {
		if slices.Contains(requested.Features, f) {
			out.Features = append(out.Features, f)
		}
	}

	return out.Normalized()
}

func defaultPermissions(access proxy.AccessResponse) Permissions {
	p := Permissions{AllData: true}
	if slices.Contains(access.Features, proxy.FeatureEthNode) {
		p.Features = []string{proxy.FeatureEthNode}
	}

	return p.Normalized()
}

func (s *Service) accessFor(ctx context.Context, principal string) (proxy.AccessResponse, error) {
	var access proxy.AccessResponse

	headers, err := s.proxyHeaders(ctx, s.proxyAud, principal, accessClientID, accessGrantID, Permissions{})
	if err != nil {
		return access, err
	}

	if err := s.proxyGet(ctx, "/access", headers, &access); err != nil {
		return access, err
	}

	if access.Datasources == nil {
		access.Datasources = []proxy.AccessDatasource{}
	}

	if access.Workflows == nil {
		access.Workflows = []proxy.AccessWorkflow{}
	}

	access.Features = nonNil(access.Features)

	return access, nil
}

func (s *Service) proxyGet(ctx context.Context, path string, headers http.Header, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.proxyURL+path, nil)
	if err != nil {
		return err
	}

	req.Header = headers.Clone()

	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: status %d", path, resp.StatusCode)
	}

	return json.NewDecoder(resp.Body).Decode(v)
}
