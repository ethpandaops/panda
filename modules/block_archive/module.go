package blockarchive

import (
	"context"
	"fmt"
	"maps"
	"net/url"

	"gopkg.in/yaml.v3"

	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/types"
)

// Compile-time interface checks.
var (
	_ module.Module                 = (*Module)(nil)
	_ module.DefaultEnabled         = (*Module)(nil)
	_ module.DatasourceInfoProvider = (*Module)(nil)
	_ module.ExamplesProvider       = (*Module)(nil)
)

// Module implements the module.Module interface for the Block Archive module.
type Module struct {
	cfg Config
}

// New creates a new Block Archive module.
func New() *Module {
	return &Module{}
}

func (m *Module) Name() string { return "block_archive" }

// DefaultEnabled implements module.DefaultEnabled.
// Block Archive is enabled by default since it requires no configuration.
func (m *Module) DefaultEnabled() bool { return true }

func (m *Module) Init(rawConfig []byte) error {
	if len(rawConfig) == 0 {
		return nil
	}

	return yaml.Unmarshal(rawConfig, &m.cfg)
}

func (m *Module) ApplyDefaults() {}

func (m *Module) Validate() error {
	raw := m.cfg.baseURL()

	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid block_archive url %q: %w", raw, err)
	}

	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("block_archive url scheme must be http or https, got %q", parsed.Scheme)
	}

	if parsed.Host == "" {
		return fmt.Errorf("block_archive url %q has no host", raw)
	}

	if parsed.User != nil {
		return fmt.Errorf("block_archive url %q must not contain userinfo", raw)
	}

	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("block_archive url %q must not contain a query or fragment", raw)
	}

	return nil
}

// URL returns the configured block-archiver base URL.
func (m *Module) URL() string {
	return m.cfg.baseURL()
}

// DatasourceInfo returns empty since the block archive is a single hosted
// service, not a per-network datasource.
func (m *Module) DatasourceInfo() []types.DatasourceInfo {
	return nil
}

func (m *Module) Examples() map[string]types.ExampleCategory {
	result := make(map[string]types.ExampleCategory, len(queryExamples))
	maps.Copy(result, queryExamples)

	return result
}

func (m *Module) Start(_ context.Context) error { return nil }

func (m *Module) Stop(_ context.Context) error { return nil }
