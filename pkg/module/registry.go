package module

import (
	"context"
	"fmt"
	"maps"
	"sync"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/types"
)

type Registry struct {
	log         logrus.FieldLogger
	mu          sync.RWMutex
	all         map[string]Module
	initialized []Module
}

func NewRegistry(log logrus.FieldLogger) *Registry {
	return &Registry{
		log:         log.WithField("component", "module_registry"),
		all:         make(map[string]Module, 8),
		initialized: make([]Module, 0, 8),
	}
}

func (r *Registry) Add(ext Module) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.all[ext.Name()] = ext
	r.log.WithField("module", ext.Name()).Debug("Registered module")
}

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

func (r *Registry) Initialized() []Module {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]Module, len(r.initialized))
	copy(result, r.initialized)

	return result
}

func (r *Registry) All() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	names := make([]string, 0, len(r.all))
	for name := range r.all {
		names = append(names, name)
	}

	return names
}

func (r *Registry) Get(name string) Module {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.all[name]
}

func (r *Registry) IsInitialized(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.isInitializedLocked(name)
}

func (r *Registry) isInitializedLocked(name string) bool {
	for _, ext := range r.initialized {
		if ext.Name() == name {
			return true
		}
	}

	return false
}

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
