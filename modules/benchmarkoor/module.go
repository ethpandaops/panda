package benchmarkoor

import (
	"context"
	"maps"

	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/types"
)

var (
	_ module.Module           = (*Module)(nil)
	_ module.ExamplesProvider = (*Module)(nil)
)

type Module struct {
}

func New() *Module { return &Module{} }

func (m *Module) Name() string { return "benchmarkoor" }

func (m *Module) Init(_ []byte) error { return nil }

func (m *Module) ApplyDefaults() {}

func (m *Module) Validate() error {
	return nil
}

func (m *Module) Examples() map[string]types.ExampleCategory {
	result := make(map[string]types.ExampleCategory, len(queryExamples))
	maps.Copy(result, queryExamples)

	return result
}

func (m *Module) Start(_ context.Context) error { return nil }

func (m *Module) Stop(_ context.Context) error { return nil }
