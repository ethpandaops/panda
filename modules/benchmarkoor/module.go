// Package benchmarkoor integrates the benchmarkoor execution-client
// benchmarking service. The proxy holds the benchmarkoor API URL and read-only
// API key, and the module
// exposes read operations over indexed benchmark runs, suites, and per-test
// performance stats.
package benchmarkoor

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

// Module implements the module.Module interface for benchmarkoor.
type Module struct {
}

// New creates a new benchmarkoor module.
func New() *Module { return &Module{} }

func (m *Module) Name() string { return "benchmarkoor" }

func (m *Module) Init(_ []byte) error { return nil }

// ApplyDefaults sets default values before validation.
func (m *Module) ApplyDefaults() {}

// Validate checks that the parsed config is valid.
func (m *Module) Validate() error {
	return nil
}

// Examples returns query examples for the benchmarkoor module.
func (m *Module) Examples() map[string]types.ExampleCategory {
	result := make(map[string]types.ExampleCategory, len(queryExamples))
	maps.Copy(result, queryExamples)

	return result
}

// Start performs async initialization.
func (m *Module) Start(_ context.Context) error { return nil }

// Stop cleans up resources.
func (m *Module) Stop(_ context.Context) error { return nil }
