package module

import (
	"context"
	"fmt"
	"maps"
	"sync"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/types"
)

// Registry tracks all compiled-in modules and which ones are
// initialized (have config and passed Init/Validate).
type Registry struct {
	log         logrus.FieldLogger
	mu          sync.RWMutex
	all         map[string]Module
	initialized []Module
}

// NewRegistry creates a new module registry.
func NewRegistry(log logrus.FieldLogger) *Registry {
	return &Registry{
		log:         log.WithField("component", "module_registry"),
		all:         make(map[string]Module, 8),
		initialized: make([]Module, 0, 8),
	}
}

// Add registers a compiled-in module by name.
// This does not initialize the module; call InitModule for that.
func (r *Registry) Add(ext Module) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.all[ext.Name()] = ext
	r.log.WithField("module", ext.Name()).Debug("Registered module")
}

// InitModule initializes a module with the given raw YAML config.
// It calls Init, ApplyDefaults, and Validate in sequence.
// Returns ErrNoValidConfig if the module has no valid configuration entries,
// which should be handled by the caller as a graceful skip.
func (r *Registry) InitModule(name string, rawConfig []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	ext, ok := r.all[name]
	if !ok {
		return fmt.Errorf("unknown module %q", name)
	}

	if err := ext.Init(rawConfig); err != nil {
		return fmt.Errorf("initializing module %q: %w", name, err)
	}

	ext.ApplyDefaults()

	if err := ext.Validate(); err != nil {
		return fmt.Errorf("validating module %q: %w", name, err)
	}

	r.initialized = append(r.initialized, ext)

	r.log.WithField("module", name).Info("Module initialized")

	return nil
}

// Initialized returns all modules that passed Init/Validate.
func (r *Registry) Initialized() []Module {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]Module, len(r.initialized))
	copy(result, r.initialized)

	return result
}

// All returns the names of all compiled-in modules.
func (r *Registry) All() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	names := make([]string, 0, len(r.all))
	for name := range r.all {
		names = append(names, name)
	}

	return names
}

// Get returns a module by name, or nil if not found.
func (r *Registry) Get(name string) Module {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.all[name]
}

// IsInitialized reports whether the named module was initialized successfully.
func (r *Registry) IsInitialized(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.isInitializedLocked(name)
}

// isInitializedLocked returns whether the named module is already in the
// initialized set. Caller must hold r.mu (read or write).
func (r *Registry) isInitializedLocked(name string) bool {
	for _, ext := range r.initialized {
		if ext.Name() == name {
			return true
		}
	}

	return false
}

// StartAll starts all initialized modules.
func (r *Registry) StartAll(ctx context.Context) error {
	r.mu.RLock()
	modules := make([]Module, len(r.initialized))
	copy(modules, r.initialized)
	r.mu.RUnlock()

	for _, ext := range modules {
		if err := ext.Start(ctx); err != nil {
			return fmt.Errorf("starting module %q: %w", ext.Name(), err)
		}

		r.log.WithField("module", ext.Name()).Info("Module started")
	}

	return nil
}

// StopAll stops all initialized modules.
func (r *Registry) StopAll(ctx context.Context) {
	r.mu.RLock()
	modules := make([]Module, len(r.initialized))
	copy(modules, r.initialized)
	r.mu.RUnlock()

	for _, ext := range modules {
		if err := ext.Stop(ctx); err != nil {
			r.log.WithError(err).WithField("module", ext.Name()).Warn("Failed to stop module")
		}
	}
}

// Examples aggregates query examples from all initialized modules.
func (r *Registry) Examples() map[string]types.ExampleCategory {
	r.mu.RLock()
	modules := make([]Module, len(r.initialized))
	copy(modules, r.initialized)
	r.mu.RUnlock()

	result := make(map[string]types.ExampleCategory, 16)

	for _, ext := range modules {
		provider, ok := ext.(ExamplesProvider)
		if !ok {
			continue
		}

		maps.Copy(result, provider.Examples())
	}

	return result
}

// SetCaller gives every initialized CallerAware module the caller access it
// acts through.
func (r *Registry) SetCaller(caller Caller) {
	r.mu.RLock()
	modules := make([]Module, len(r.initialized))
	copy(modules, r.initialized)
	r.mu.RUnlock()

	for _, ext := range modules {
		if aware, ok := ext.(CallerAware); ok {
			aware.SetCaller(caller)
		}
	}
}
