package clickhouse

import (
	"context"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/module"
)

// Compile-time interface checks.
var (
	_ module.Module           = (*Module)(nil)
	_ module.CallerAware      = (*Module)(nil)
	_ module.ResourceProvider = (*Module)(nil)
)

// Module implements the module.Module interface for ClickHouse.
type Module struct {
	log    logrus.FieldLogger
	caller module.Caller
}

// New creates a new ClickHouse module.
func New() *Module {
	return &Module{log: logrus.WithField("module", "clickhouse")}
}

func (m *Module) Name() string { return "clickhouse" }

// SetCaller sets how schema reads reach ClickHouse as each request's caller.
func (m *Module) SetCaller(caller module.Caller) {
	m.caller = caller
}

// Init is a no-op: the module takes no config.
func (m *Module) Init(_ []byte) error { return nil }

// ApplyDefaults sets default values before validation.
func (m *Module) ApplyDefaults() {}

// Validate checks that the parsed config is valid.
func (m *Module) Validate() error { return nil }

// RegisterResources registers ClickHouse schema resources.
func (m *Module) RegisterResources(log logrus.FieldLogger, reg module.ResourceRegistry) error {
	m.log = log.WithField("module", "clickhouse")
	m.registerSchemaResources(reg)

	return nil
}

// Start performs async initialization.
func (m *Module) Start(_ context.Context) error { return nil }

// Stop cleans up resources.
func (m *Module) Stop(_ context.Context) error { return nil }
