// Package devnet relays API calls to devnet services (spamoor, assertoor, upgradoor)
// through the proxy, which acts on the devnet as the caller. The
// module is active when the proxy advertises at least one devnet service to
// the caller; network-to-service resolution comes from cartographoor.
package devnet

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"sync"

	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/types"
)

// Compile-time interface checks.
var (
	_ module.Module                 = (*Module)(nil)
	_ module.ProxyDiscoverable      = (*Module)(nil)
	_ module.SandboxEnvProvider     = (*Module)(nil)
	_ module.DatasourceInfoProvider = (*Module)(nil)
	_ module.ExamplesProvider       = (*Module)(nil)
	_ module.PythonAPIDocsProvider  = (*Module)(nil)
)

// Module implements the module.Module interface for the devnet relay.
type Module struct {
	dsMu        sync.RWMutex
	datasources []types.DatasourceInfo
}

// New creates a new devnet module.
func New() *Module { return &Module{} }

func (m *Module) Name() string { return "devnet" }

// InitFromDiscovery keeps the devnet services the proxy advertises. Safe to
// call repeatedly; an empty list deactivates the module.
func (m *Module) InitFromDiscovery(datasources []types.DatasourceInfo) error {
	filtered := make([]types.DatasourceInfo, 0, len(datasources))

	for _, ds := range datasources {
		if ds.Type == "devnet" {
			filtered = append(filtered, ds)
		}
	}

	m.dsMu.Lock()
	m.datasources = filtered
	m.dsMu.Unlock()

	if len(filtered) == 0 {
		return module.ErrNoValidConfig
	}

	return nil
}

// Init is a no-op: services come from proxy discovery.
func (m *Module) Init(_ []byte) error { return nil }

// ApplyDefaults sets default values before validation.
func (m *Module) ApplyDefaults() {}

// Validate checks that the discovered services are uniquely named.
func (m *Module) Validate() error {
	m.dsMu.RLock()
	defer m.dsMu.RUnlock()

	names := make(map[string]struct{}, len(m.datasources))
	for i, ds := range m.datasources {
		if ds.Name == "" {
			return fmt.Errorf("datasource[%d].name is required", i)
		}

		if _, exists := names[ds.Name]; exists {
			return fmt.Errorf("datasource[%d].name %q is duplicated", i, ds.Name)
		}

		names[ds.Name] = struct{}{}
	}

	return nil
}

// SandboxEnv exposes the relayed service names to sandbox code.
func (m *Module) SandboxEnv() (map[string]string, error) {
	m.dsMu.RLock()
	defer m.dsMu.RUnlock()

	if len(m.datasources) == 0 {
		return nil, nil
	}

	names := make([]string, 0, len(m.datasources))
	for _, ds := range m.datasources {
		names = append(names, ds.Name)
	}

	namesJSON, err := json.Marshal(names)
	if err != nil {
		return nil, fmt.Errorf("marshaling devnet services: %w", err)
	}

	return map[string]string{"ETHPANDAOPS_DEVNET_SERVICES": string(namesJSON)}, nil
}

// DatasourceInfo returns datasource metadata for datasources:// resources.
func (m *Module) DatasourceInfo() []types.DatasourceInfo {
	m.dsMu.RLock()
	defer m.dsMu.RUnlock()

	result := make([]types.DatasourceInfo, len(m.datasources))
	copy(result, m.datasources)

	return result
}

// Examples returns query examples for the devnet module.
func (m *Module) Examples() map[string]types.ExampleCategory {
	result := make(map[string]types.ExampleCategory, len(queryExamples))
	maps.Copy(result, queryExamples)

	return result
}

// PythonAPIDocs returns the devnet module documentation.
func (m *Module) PythonAPIDocs() map[string]types.ModuleDoc {
	return map[string]types.ModuleDoc{
		"devnet": {
			Description: "Call spamoor (transaction spammers), assertoor (test runner) and upgradoor (staged image rollouts) APIs on a devnet through the proxy, " +
				"which acts as you on the devnet: writes need devnet access (ethpandaops team), other callers run anonymously " +
				"with public reads only. Paths are the service's own /api/... routes; " +
				"spamoor: GET /api/spammers, /api/scenarios, /api/spammer/{id}, /api/spammer/{id}/logs, /api/clients; " +
				"POST /api/spammer {name, description, scenario, config (YAML string), startImmediately}, " +
				"/api/spammer/{id}/start, /api/spammer/{id}/pause; PUT /api/spammer/{id} {name, description, config}; " +
				"DELETE /api/spammer/{id}. assertoor: GET /api/v1/tests, /api/v1/test_runs, /api/v1/test_run/{runId}, " +
				"/api/v1/test_run/{runId}/status, /api/v1/test_run/{runId}/details; " +
				"POST /api/v1/test_runs/schedule {test_id, config, allow_duplicate}, /api/v1/test_run/{runId}/cancel. " +
				"upgradoor: GET /api/v1/public/hosts, /api/v1/public/images, /api/v1/public/network, /api/v1/rollouts, " +
				"/api/v1/hosts, /api/v1/hosts/{name}, /api/v1/images, /api/v1/plan, /api/v1/clients, " +
				"/api/v1/settings (policyImage, policyKinds, policyClients); " +
				"POST /api/v1/actions/resume {rollout, reason} (approves a rollout waiting under a manual policy), " +
				"/api/v1/actions/pause {rollout, reason}, /api/v1/actions/abort {rollout, reason}, " +
				"/api/v1/actions/client-policy {client, kind (el, cl, vc), policy, reason} (policy auto lets that one client's images " +
				"roll without approval, manual holds them, empty returns it to the kind's default), " +
				"/api/v1/actions/roll {hosts, containers, staggered}, /api/v1/actions/hold and /api/v1/actions/unhold {hosts, reason}. " +
				"Streaming (/stream, /events) endpoints are not supported.",
			Functions: map[string]types.FunctionDoc{
				"list_services": {Signature: "list_services() -> list[str]", Description: "Devnet services the proxy relays for you (e.g. ['assertoor', 'spamoor', 'upgradoor'])"},
				"list_networks": {Signature: "list_networks() -> list[dict]", Description: "Active networks with spamoor, assertoor or upgradoor: each {name, type, extra: {services: {service: {url, relayed}}}}"},
				"request":       {Signature: "request(network, service, method, path, json=None, params=None) -> Any", Description: "Call a service API path (e.g. 'POST', '/api/spammer/12/start'); JSON responses are parsed, others return text. Raises on non-2xx"},
			},
		},
	}
}

// Start performs async initialization.
func (m *Module) Start(_ context.Context) error { return nil }

// Stop cleans up resources.
func (m *Module) Stop(_ context.Context) error { return nil }
