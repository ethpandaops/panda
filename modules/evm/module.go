package evm

import (
	"context"
	"maps"
	"sync"

	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/types"
)

// Compile-time interface checks.
var (
	_ module.Module            = (*Module)(nil)
	_ module.ProxyDiscoverable = (*Module)(nil)
	_ module.ExamplesProvider  = (*Module)(nil)
)

// Module exposes EVM faucet examples. It activates when an ethnode datasource
// is available.
type Module struct {
	dsMu        sync.RWMutex
	datasources []types.DatasourceInfo
}

// New creates a new evm module.
func New() *Module { return &Module{} }

func (m *Module) Name() string { return "evm" }

// InitFromDiscovery activates the module when ethnode datasources are present.
// The evm module delegates all RPC execution to ethnode — it never holds its
// own proxy credentials.
func (m *Module) InitFromDiscovery(datasources []types.DatasourceInfo) error {
	filtered := make([]types.DatasourceInfo, 0, len(datasources))

	for _, ds := range datasources {
		if ds.Type == "ethnode" {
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

func (m *Module) Init(_ []byte) error { return nil }
func (m *Module) ApplyDefaults()      {}
func (m *Module) Validate() error     { return nil }

func (m *Module) Start(_ context.Context) error { return nil }
func (m *Module) Stop(_ context.Context) error  { return nil }

// Examples returns query examples for the evm module.
func (m *Module) Examples() map[string]types.ExampleCategory {
	result := make(map[string]types.ExampleCategory, len(queryExamples))
	maps.Copy(result, queryExamples)

	return result
}
