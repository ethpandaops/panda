// Package module defines the base lifecycle contract for built-in
// integrations plus optional capability interfaces for examples, resources,
// and acting for a request's caller.
package module

import (
	"context"
	"errors"
	"net/url"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/cartographoor"
	"github.com/ethpandaops/panda/pkg/types"
)

// ErrNoValidConfig indicates that a module was configured but has no valid
// entries (e.g., all clusters/instances have empty required fields).
// This is not an error - the module should be skipped gracefully.
var ErrNoValidConfig = errors.New("no valid configuration entries")

// CartographoorAware is an optional interface for modules that need
// network discovery data.
type CartographoorAware interface {
	SetCartographoorClient(client cartographoor.CartographoorClient)
}

// Caller reaches the proxies as the person or agent a request runs for. The
// server has no view of its own: what exists is what the caller can see.
type Caller struct {
	// Datasources lists the datasources the caller can see across every
	// proxy, each tagged with the proxy that owns it.
	Datasources func(ctx context.Context) ([]types.DatasourceInfo, error)
	// ClickHouseQuery runs SQL on a ClickHouse datasource as the caller and
	// returns the raw response body.
	ClickHouseQuery func(ctx context.Context, datasource, sql string, params url.Values) ([]byte, error)
}

// CallerAware is an optional interface for modules that read datasources or
// query them on behalf of each request's caller.
type CallerAware interface {
	SetCaller(caller Caller)
}

// EnabledAware is an optional interface for modules that can be
// initialized but still disabled via config.
type EnabledAware interface {
	Enabled() bool
}

// ResourceRegistry is the interface modules use to register MCP resources.
// This avoids a circular dependency between module and resource packages.
// pkg/resource.Registry satisfies this interface.
type ResourceRegistry interface {
	RegisterStatic(res types.StaticResource)
	RegisterTemplate(res types.TemplateResource)
}

// ExamplesProvider contributes query examples to the semantic search index.
type ExamplesProvider interface {
	Examples() map[string]types.ExampleCategory
}

// ResourceProvider contributes custom MCP resources.
type ResourceProvider interface {
	RegisterResources(log logrus.FieldLogger, reg ResourceRegistry) error
}

// Module is the minimal lifecycle/config contract for built-in integrations.
// Optional capabilities are expressed through the provider interfaces above.
type Module interface {
	// Name returns the module identifier (e.g. "clickhouse").
	Name() string

	// Init parses the raw YAML config section for this module.
	Init(rawConfig []byte) error

	// ApplyDefaults sets default values before validation.
	ApplyDefaults()

	// Validate checks that the parsed config is valid.
	Validate() error

	// Start performs async initialization (e.g. schema discovery).
	Start(ctx context.Context) error

	// Stop cleans up resources.
	Stop(ctx context.Context) error
}
