package hosted

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/ethpandaops/panda/pkg/proxy"
)

// Permissions are what a person granted an agent connection. Datasources are
// "<type>/<name>" ids, Workflows are workflow ids and Features are
// proxy.FeatureEthNode, proxy.FeatureFaucet and proxy.FeatureUploads.
// AllData covers every datasource and read-only node requests.
type Permissions struct {
	AllData     bool     `json:"all_data"`
	Datasources []string `json:"datasources"`
	Workflows   []string `json:"workflows"`
	Features    []string `json:"features"`
}

// Datasource reports whether the connection may query the datasource with
// this "<type>/<name>" id.
func (p Permissions) Datasource(id string) bool {
	return p.AllData || slices.Contains(p.Datasources, id)
}

// DatasourceOfType reports whether the connection may query any datasource
// of this type.
func (p Permissions) DatasourceOfType(typ string) bool {
	return p.AllData || slices.ContainsFunc(p.Datasources, func(id string) bool { return strings.HasPrefix(id, typ+"/") })
}

// DatasourcesOfType lists the names of the granted datasources of this type.
// It is empty when AllData covers them all.
func (p Permissions) DatasourcesOfType(typ string) []string {
	var names []string

	for _, id := range p.Datasources {
		if name, ok := strings.CutPrefix(id, typ+"/"); ok {
			names = append(names, name)
		}
	}

	return names
}

// Workflow reports whether the connection may start and follow the workflow.
func (p Permissions) Workflow(id string) bool {
	return slices.Contains(p.Workflows, id)
}

// Feature reports whether the connection was granted the feature.
func (p Permissions) Feature(name string) bool {
	return slices.Contains(p.Features, name)
}

// NodeRead reports whether the connection may make read-only Ethereum node
// requests.
func (p Permissions) NodeRead() bool {
	return p.AllData || p.Feature(proxy.FeatureEthNode)
}

// Actions reports whether the connection may do anything with side effects:
// start a workflow, use the faucet or publish uploads.
func (p Permissions) Actions() bool {
	return len(p.Workflows) > 0 || p.Feature(proxy.FeatureFaucet) || p.Feature(proxy.FeatureUploads)
}

func (p Permissions) empty() bool {
	return !p.AllData && len(p.Datasources) == 0 && len(p.Workflows) == 0 && len(p.Features) == 0
}

func (p Permissions) normalized() Permissions {
	p.Datasources = nonNil(p.Datasources)
	p.Workflows = nonNil(p.Workflows)
	p.Features = nonNil(p.Features)

	return p
}

func (p Permissions) delegated() proxy.DelegatedPermissions {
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

	return out.normalized()
}

func defaultPermissions(access proxy.AccessResponse) Permissions {
	p := Permissions{AllData: true}
	if slices.Contains(access.Features, proxy.FeatureEthNode) {
		p.Features = []string{proxy.FeatureEthNode}
	}

	return p.normalized()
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
