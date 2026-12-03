package cbt

import (
	"context"
	"fmt"
	"maps"

	"github.com/ethpandaops/panda/pkg/cartographoor"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/types"
)

// Compile-time interface checks.
var (
	_ module.Module                 = (*Module)(nil)
	_ module.DefaultEnabled         = (*Module)(nil)
	_ module.CartographoorAware     = (*Module)(nil)
	_ module.DatasourceInfoProvider = (*Module)(nil)
	_ module.ExamplesProvider       = (*Module)(nil)
)

// Module implements the module.Module interface for the CBT module.
type Module struct {
	cartographoorClient cartographoor.CartographoorClient
}

// New creates a new CBT module.
func New() *Module {
	return &Module{}
}

// NetworkBaseURL returns the CBT instance base URL for a network, derived from
// the standard ethpandaops.io naming convention. Cartographoor discovery does
// not expose a CBT service URL, so the per-network host is derived here.
func NetworkBaseURL(network string) string {
	return fmt.Sprintf("https://cbt.%s.ethpandaops.io", network)
}

func (m *Module) Name() string { return "cbt" }

// DefaultEnabled implements module.DefaultEnabled.
// CBT is enabled by default since it requires no configuration.
func (m *Module) DefaultEnabled() bool { return true }

func (m *Module) Init(_ []byte) error { return nil }

func (m *Module) ApplyDefaults() {}

func (m *Module) Validate() error {
	return nil
}

// DatasourceInfo returns empty since networks are the datasources,
// and those come from cartographoor.
func (m *Module) DatasourceInfo() []types.DatasourceInfo {
	return nil
}

func (m *Module) Examples() map[string]types.ExampleCategory {
	result := make(map[string]types.ExampleCategory, len(queryExamples))
	maps.Copy(result, queryExamples)

	return result
}

// SetCartographoorClient implements module.CartographoorAware.
// This is called by the builder to inject the cartographoor client.
func (m *Module) SetCartographoorClient(client cartographoor.CartographoorClient) {
	m.cartographoorClient = client
}

func (m *Module) Start(_ context.Context) error { return nil }

func (m *Module) Stop(_ context.Context) error { return nil }
