package cbt

import (
	"context"
	"fmt"
	"maps"

	"github.com/ethpandaops/panda/pkg/cartographoor"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/types"
)

var (
	_ module.Module             = (*Module)(nil)
	_ module.CartographoorAware = (*Module)(nil)
	_ module.ExamplesProvider   = (*Module)(nil)
)

type Module struct {
	cartographoorClient cartographoor.CartographoorClient
}

func New() *Module {
	return &Module{}
}

func NetworkBaseURL(network string) string {
	return fmt.Sprintf("https://cbt.%s.ethpandaops.io", network)
}

func (m *Module) Name() string { return "cbt" }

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

func (m *Module) SetCartographoorClient(client cartographoor.CartographoorClient) {
	m.cartographoorClient = client
}

func (m *Module) Start(_ context.Context) error { return nil }

func (m *Module) Stop(_ context.Context) error { return nil }
