package clickhouse

import (
	"context"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/module"
)

var (
	_ module.Module           = (*Module)(nil)
	_ module.CallerAware      = (*Module)(nil)
	_ module.ResourceProvider = (*Module)(nil)
)

type Module struct {
	log    logrus.FieldLogger
	caller module.Caller
}

func New() *Module {
	return &Module{log: logrus.WithField("module", "clickhouse")}
}

func (m *Module) Name() string { return "clickhouse" }

func (m *Module) SetCaller(caller module.Caller) {
	m.caller = caller
}

func (m *Module) Init(_ []byte) error { return nil }

func (m *Module) ApplyDefaults() {}

func (m *Module) Validate() error { return nil }

func (m *Module) RegisterResources(log logrus.FieldLogger, reg module.ResourceRegistry) error {
	m.log = log.WithField("module", "clickhouse")
	m.registerSchemaResources(reg)

	return nil
}

func (m *Module) Start(_ context.Context) error { return nil }

func (m *Module) Stop(_ context.Context) error { return nil }
