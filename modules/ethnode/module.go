package ethnode

import (
	"context"
	"maps"

	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/types"
)

// Compile-time interface checks.
var (
	_ module.Module           = (*Module)(nil)
	_ module.ExamplesProvider = (*Module)(nil)
)

// Module implements the module.Module interface for direct Ethereum node API access.
type Module struct{}

// New creates a new ethnode module.
func New() *Module {
	return &Module{}
}

func (m *Module) Name() string { return "ethnode" }

func (m *Module) Init(_ []byte) error { return nil }

func (m *Module) ApplyDefaults() {}

func (m *Module) Validate() error { return nil }

// Examples returns query examples for ethnode.
func (m *Module) Examples() map[string]types.ExampleCategory {
	result := make(map[string]types.ExampleCategory, len(queryExamples))
	maps.Copy(result, queryExamples)

	return result
}

func (m *Module) Start(_ context.Context) error { return nil }

func (m *Module) Stop(_ context.Context) error { return nil }
