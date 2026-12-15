// Package devnet documents the devnet relay: spamoor, assertoor and upgradoor
// APIs on a devnet, called through the proxy, which acts on the devnet as the
// caller. Services holds the operations generated from each service's API
// spec in specs/; the server runs them and the CLI makes each a command.
package devnet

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

// Module implements the module.Module interface for the devnet relay.
type Module struct{}

// New creates a new devnet module.
func New() *Module { return &Module{} }

func (m *Module) Name() string { return "devnet" }

func (m *Module) Init(_ []byte) error { return nil }

func (m *Module) ApplyDefaults() {}

func (m *Module) Validate() error { return nil }

// Examples returns query examples for the devnet relay.
func (m *Module) Examples() map[string]types.ExampleCategory {
	result := commandExamples()
	maps.Copy(result, queryExamples)

	return result
}

func (m *Module) Start(_ context.Context) error { return nil }

func (m *Module) Stop(_ context.Context) error { return nil }
