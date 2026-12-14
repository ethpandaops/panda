// Package datasets ships dataset knowledge packs that describe how to query
// datasets stored in a generic transport (currently ClickHouse). A dataset is a
// named body of data (e.g. xatu-raw, xatu-cbt, otel-logs); its pack is content
// only — examples and getting-started guidance — and ships co-versioned with the
// release. The generic transport modules hold no dataset-specific knowledge.
package datasets

import (
	"context"
	"embed"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/sirupsen/logrus"
	"gopkg.in/yaml.v3"

	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/types"
)

// Compile-time interface checks.
var (
	_ module.Module           = (*Module)(nil)
	_ module.CallerAware      = (*Module)(nil)
	_ module.ExamplesProvider = (*Module)(nil)
	_ module.ResourceProvider = (*Module)(nil)
)

//go:embed */manifest.yaml */examples.yaml */getting-started.md
var packFS embed.FS

type manifest struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

type pack struct {
	name        string
	description string
	// examples are stamped with Dataset = pack name at load time.
	examples       map[string]types.ExampleCategory
	gettingStarted string
}

// placement records that a datasource visible to the caller declared this
// dataset.
type placement struct {
	Datasource string            `json:"datasource"`
	Params     map[string]string `json:"params,omitempty"`
	Notes      string            `json:"notes,omitempty"`
}

type declarations struct {
	active     map[string]bool
	placements map[string][]placement
	clickhouse bool
}

// Module contributes dataset knowledge packs (examples + getting-started) to the
// registry. It owns no transport; the generic ClickHouse module executes the
// queries these packs describe. The dataset resources are scoped per request to
// the datasets declared via proxy `contains` on the datasources the caller can
// see; when the caller has ClickHouse datasources and none declares any, all
// packs are shown (back-compatible).
type Module struct {
	log   logrus.FieldLogger
	packs []pack

	mu     sync.RWMutex
	loaded bool
	caller module.Caller
	// warnedUnknown dedupes warnings about declared datasets with no matching
	// pack, so they are not repeated on every request.
	warnedUnknown map[string]bool
	warnedNoMatch bool
}

// New creates a new datasets module.
func New() *Module {
	return &Module{
		log:           logrus.WithField("module", "datasets"),
		warnedUnknown: make(map[string]bool, 4),
	}
}

func (m *Module) Name() string { return "datasets" }

// Init loads the embedded packs. The module takes no configuration.
func (m *Module) Init(_ []byte) error { return m.ensureLoaded() }

// ApplyDefaults is a no-op; packs are static content.
func (m *Module) ApplyDefaults() {}

// Validate is a no-op; embedded packs are validated at load time.
func (m *Module) Validate() error { return nil }

// Start is a no-op.
func (m *Module) Start(_ context.Context) error { return nil }

// Stop is a no-op.
func (m *Module) Stop(_ context.Context) error { return nil }

// SetCaller sets how the dataset resources list the datasources visible to
// each request's caller. Without a caller, no dataset is active.
func (m *Module) SetCaller(caller module.Caller) {
	m.mu.Lock()
	m.caller = caller
	m.mu.Unlock()
}

func (m *Module) callerDeclarations(ctx context.Context) (declarations, error) {
	m.mu.RLock()
	list := m.caller.Datasources
	m.mu.RUnlock()

	decl := declarations{
		active:     make(map[string]bool, 4),
		placements: make(map[string][]placement, 4),
	}

	if list == nil {
		return decl, nil
	}

	datasources, err := list(ctx)
	if err != nil {
		return decl, fmt.Errorf("listing your datasources: %w", err)
	}

	for _, ds := range datasources {
		decl.clickhouse = decl.clickhouse || ds.Type == "clickhouse"

		for _, b := range ds.Contents {
			if b.Dataset == "" {
				continue
			}

			decl.active[b.Dataset] = true
			decl.placements[b.Dataset] = append(decl.placements[b.Dataset], placement{
				Datasource: ds.Name,
				Params:     b.Params,
				Notes:      b.Notes,
			})
		}
	}

	m.warnUnknown(decl.active)

	return decl, nil
}

func (m *Module) warnUnknown(active map[string]bool) {
	known := make(map[string]bool, len(m.packs))
	for _, p := range m.packs {
		known[p.name] = true
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	matched := 0

	for name := range active {
		if known[name] {
			matched++

			continue
		}

		if !m.warnedUnknown[name] {
			m.warnedUnknown[name] = true
			m.log.WithField("dataset", name).
				Warn("Proxy declares a dataset with no matching knowledge pack in this release; check for a typo or upgrade panda")
		}
	}

	if len(active) > 0 && matched == 0 && !m.warnedNoMatch {
		m.warnedNoMatch = true
		m.log.Warn("No declared dataset matches a shipped knowledge pack; no dataset guidance will be surfaced — fix the proxy contains declarations or upgrade panda")
	}
}

func (m *Module) ensureLoaded() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.loaded {
		return nil
	}

	entries, err := packFS.ReadDir(".")
	if err != nil {
		return fmt.Errorf("reading dataset packs: %w", err)
	}

	packs := make([]pack, 0, len(entries))

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		p, err := loadPack(entry.Name())
		if err != nil {
			return fmt.Errorf("loading dataset pack %q: %w", entry.Name(), err)
		}

		packs = append(packs, p)
	}

	sort.Slice(packs, func(i, j int) bool { return packs[i].name < packs[j].name })

	m.packs = packs
	m.loaded = true

	return nil
}

func loadPack(dir string) (pack, error) {
	p := pack{name: dir}

	manifestBytes, err := packFS.ReadFile(dir + "/manifest.yaml")
	if err != nil {
		return p, fmt.Errorf("reading manifest: %w", err)
	}

	var mf manifest
	if err := yaml.Unmarshal(manifestBytes, &mf); err != nil {
		return p, fmt.Errorf("parsing manifest: %w", err)
	}

	if mf.Name != "" {
		p.name = mf.Name
	}

	if mf.Description == "" {
		return p, fmt.Errorf("manifest description is required (rendered as the pack's section heading)")
	}

	p.description = mf.Description

	exampleBytes, err := packFS.ReadFile(dir + "/examples.yaml")
	if err != nil {
		return p, fmt.Errorf("reading examples: %w", err)
	}

	if err := yaml.Unmarshal(exampleBytes, &p.examples); err != nil {
		return p, fmt.Errorf("parsing examples: %w", err)
	}

	// Stamp pack identity on every example so downstream consumers (search
	// filtering, result display) know which dataset an example belongs to.
	for key, cat := range p.examples {
		for i := range cat.Examples {
			cat.Examples[i].Dataset = p.name
		}

		p.examples[key] = cat
	}

	gsBytes, err := packFS.ReadFile(dir + "/getting-started.md")
	if err != nil {
		return p, fmt.Errorf("reading getting-started: %w", err)
	}

	p.gettingStarted = strings.TrimSpace(string(gsBytes))

	return p, nil
}

// activePacks returns the packs to expose, scoped to the declared datasets.
// A caller with no ClickHouse datasource gets none. Otherwise an empty set
// means nothing visible declares anything (old proxy) — with no information,
// all packs are exposed. A non-empty set is authoritative even
// when nothing matches: the deployment said what it contains, and surfacing
// packs for other datasets would hand the assistant guidance that is known to
// be wrong here.
func (m *Module) activePacks(decl declarations) []pack {
	if !decl.clickhouse {
		return nil
	}

	if len(decl.active) == 0 {
		return m.packs
	}

	out := make([]pack, 0, len(m.packs))
	for _, p := range m.packs {
		if decl.active[p.name] {
			out = append(out, p)
		}
	}

	return out
}

// Examples aggregates query examples across all packs. Categories that
// appear in more than one pack (e.g. a category split across xatu-raw and
// xatu-cbt) are merged so no examples are dropped. Examples are never filtered
// against the live schema: a stale example fails loudly at query time where
// the agent can see and recover from it, whereas serve-time hiding is
// invisible and amplifies any discovery or parsing bug into silently missing
// guidance.
func (m *Module) Examples() map[string]types.ExampleCategory {
	result := make(map[string]types.ExampleCategory)

	for _, p := range m.packs {
		for key, cat := range p.examples {
			existing, ok := result[key]
			if !ok {
				result[key] = cat

				continue
			}

			// Merge into a fresh slice: appending in place would write into
			// the first pack's backing array.
			merged := make([]types.Example, 0, len(existing.Examples)+len(cat.Examples))
			merged = append(merged, existing.Examples...)
			merged = append(merged, cat.Examples...)
			existing.Examples = merged
			result[key] = existing
		}
	}

	return result
}
