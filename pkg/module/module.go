package module

import (
	"context"
	"errors"
	"net/url"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/cartographoor"
	"github.com/ethpandaops/panda/pkg/types"
)

var ErrNoValidConfig = errors.New("no valid configuration entries")

type CartographoorAware interface {
	SetCartographoorClient(client cartographoor.CartographoorClient)
}

type Caller struct {
	Datasources     func(ctx context.Context) ([]types.DatasourceInfo, error)
	ClickHouseQuery func(ctx context.Context, datasource, sql string, params url.Values) ([]byte, error)
}

type CallerAware interface {
	SetCaller(caller Caller)
}

type EnabledAware interface {
	Enabled() bool
}

type ResourceRegistry interface {
	RegisterStatic(res types.StaticResource)
	RegisterTemplate(res types.TemplateResource)
}

type ExamplesProvider interface {
	Examples() map[string]types.ExampleCategory
}

type ResourceProvider interface {
	RegisterResources(log logrus.FieldLogger, reg ResourceRegistry) error
}

type Module interface {
	Name() string

	Init(rawConfig []byte) error

	ApplyDefaults()

	Validate() error

	Start(ctx context.Context) error

	Stop(ctx context.Context) error
}
