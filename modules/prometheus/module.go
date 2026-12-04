package prometheus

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

// Module implements the module.Module interface for Prometheus.
type Module struct {
}

// New creates a new Prometheus module.
func New() *Module { return &Module{} }

func (m *Module) Name() string { return "prometheus" }

func (m *Module) Init(_ []byte) error { return nil }

// ApplyDefaults sets default values before validation.
func (m *Module) ApplyDefaults() {}

// Validate checks that the parsed config is valid.
func (m *Module) Validate() error {
	return nil
}

// Examples returns query examples for the Prometheus module.
func (m *Module) Examples() map[string]types.ExampleCategory {
	result := make(map[string]types.ExampleCategory, len(queryExamples))
	maps.Copy(result, queryExamples)

	return result
}

// Start performs async initialization.
func (m *Module) Start(_ context.Context) error { return nil }

// Stop cleans up resources.
func (m *Module) Stop(_ context.Context) error { return nil }
