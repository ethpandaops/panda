package searchruntime

import (
	"context"
	"fmt"
	"hash/fnv"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/cache"
	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/consensusspecs"
	"github.com/ethpandaops/panda/pkg/eips"
	"github.com/ethpandaops/panda/pkg/embedding"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/resource"
	"github.com/ethpandaops/panda/pkg/types"
	"github.com/ethpandaops/panda/runbooks"
)

type Runtime struct {
	ExampleIndex    *resource.RefreshableExampleIndex
	RunbookRegistry *runbooks.Registry
	RunbookIndex    *resource.RefreshableRunbookIndex
	EIPRegistry     *eips.Registry
	EIPIndex        *resource.RefreshableEIPIndex
	SpecsRegistry   *consensusspecs.Registry
	SpecsIndex      *resource.RefreshableConsensusSpecIndex
	OperationIndex  *resource.RefreshableOperationIndex
	embedder        embedding.Embedder
	operations      []resource.OperationDoc

	log            logrus.FieldLogger
	moduleRegistry *module.Registry
	proxyService   proxy.Service
	localCache     cache.Cache
	builtModel     string
	builtDims      int
	builtProtocol  embedding.Protocol

	activated  atomic.Bool
	activating atomic.Bool

	stop chan struct{}
	wg   sync.WaitGroup
}

const exampleRefreshInterval = 5 * time.Minute

func Build(
	ctx context.Context,
	log logrus.FieldLogger,
	moduleRegistry *module.Registry,
	proxyService proxy.Service,
	cacheDir string,
	specsCfg config.ConsensusSpecsConfig,
	operations []resource.OperationDoc,
) (*Runtime, error) {
	runtime := &Runtime{stop: make(chan struct{}), operations: operations}
	runtime.log = log
	runtime.moduleRegistry = moduleRegistry

	runbookReg, err := runbooks.NewRegistry(log)
	if err != nil {
		return nil, fmt.Errorf("creating runbook registry: %w", err)
	}

	runtime.RunbookRegistry = runbookReg

	if proxyService == nil {
		log.Warn("Proxy service unavailable; semantic search disabled")

		return runtime, nil
	}

	if router, ok := proxyService.(proxy.Router); ok && router.Primary() == nil {
		log.Warn("No external proxy configured; semantic search disabled")

		return runtime, nil
	}

	runtime.proxyService = proxyService

	if cacheDir != "" {
		localCache, cacheErr := cache.NewFilesystem(cacheDir)
		if cacheErr != nil {
			log.WithError(cacheErr).Warn("Failed to create local embedding cache, continuing without")
		} else {
			runtime.localCache = localCache
			log.WithField("dir", cacheDir).Info("Local embedding cache enabled")
		}
	}

	runtime.fetchExternalRegistries(ctx, specsCfg)

	runtime.ExampleIndex = resource.NewRefreshableExampleIndex(nil)

	if runbookReg.Count() > 0 {
		runtime.RunbookIndex = resource.NewRefreshableRunbookIndex(nil)
	} else {
		log.Warn("No runbooks found, runbook search will be disabled")
	}

	if runtime.EIPRegistry != nil {
		runtime.EIPIndex = resource.NewRefreshableEIPIndex(nil)
	}

	if runtime.SpecsRegistry != nil {
		runtime.SpecsIndex = resource.NewRefreshableConsensusSpecIndex(nil)
	}

	if len(operations) > 0 {
		runtime.OperationIndex = resource.NewRefreshableOperationIndex(nil)
	}

	runtime.activate(ctx)

	if !runtime.activated.Load() {
		log.Warn("Proxy embedding not available; semantic search will activate on the next proxy discovery once embedding is available")
	}

	return runtime, nil
}

func (r *Runtime) activate(ctx context.Context) {
	if r.activated.Load() {
		return
	}

	model, dims, protocol := resolveModel(ctx, r.proxyService)
	if model == "" {
		if r.proxyService.EmbeddingAvailable() {
			r.log.Warn("Proxy advertises embedding but all embedding protocol probes failed; semantic search stays inactive")
		}

		return
	}

	r.reindex(model, dims, protocol)
	if r.builtModel == "" {
		return
	}

	r.activated.Store(true)
	r.startRefresh(exampleSignature(resource.GetQueryExamples(r.moduleRegistry)))
}

// OnDiscover is invoked after each successful proxy discovery. It activates
// semantic search the first time the proxy advertises an embedding model, then
// becomes a no-op (the background timer owns ongoing refresh). The build runs in
// its own goroutine so it never blocks the discovery path, guarded single-flight
// so overlapping discovery events cannot trigger concurrent builds.
func (r *Runtime) OnDiscover() {
	if r.proxyService == nil || r.activated.Load() {
		return
	}

	if !r.activating.CompareAndSwap(false, true) {
		return
	}

	r.wg.Add(1)

	go func() {
		defer r.wg.Done()
		defer r.activating.Store(false)

		r.activate(context.Background())
	}()
}

func (r *Runtime) fetchExternalRegistries(ctx context.Context, specsCfg config.ConsensusSpecsConfig) {
	var wg sync.WaitGroup

	wg.Add(2)

	go func() {
		defer wg.Done()

		r.log.Info("Fetching EIPs from GitHub for search index")

		eipReg, err := eips.NewRegistry(ctx, r.log, "")
		switch {
		case err != nil:
			r.log.WithError(err).Warn("Failed to initialize EIP registry — EIP search and refs disabled")
		case eipReg.Count() == 0:
			r.log.Warn("No EIPs found — EIP search and refs disabled")
		default:
			r.EIPRegistry = eipReg
		}
	}()

	go func() {
		defer wg.Done()

		r.log.Info("Fetching consensus specs from GitHub for search index")

		specsReg, err := consensusspecs.NewRegistry(ctx, r.log, specsCfg, "")
		switch {
		case err != nil:
			r.log.WithError(err).Warn("Failed to initialize consensus specs registry — specs search and refs disabled")
		case specsReg.SpecCount() == 0:
			r.log.Warn("No consensus specs found — specs search and refs disabled")
		default:
			r.SpecsRegistry = specsReg
		}
	}()

	wg.Wait()
}

func (r *Runtime) Close() error {
	if r == nil {
		return nil
	}

	if r.stop != nil {
		select {
		case <-r.stop:
		default:
			close(r.stop)
		}
	}

	r.wg.Wait()

	if r.embedder != nil {
		return r.embedder.Close()
	}

	return nil
}

func resolveModel(ctx context.Context, proxyService proxy.Service) (string, int, embedding.Protocol) {
	tokenFn := func() string { return proxyService.RegisterToken() }

	return embedding.Probe(ctx, proxyService.URL(), tokenFn, proxyService.EmbeddingModel())
}

func (r *Runtime) newEmbedder(model string, dims int, protocol embedding.Protocol) *embedding.RemoteEmbedder {
	tokenFn := func() string { return r.proxyService.RegisterToken() }

	embedder := embedding.NewRemote(
		r.log,
		r.proxyService.URL(),
		tokenFn,
		r.proxyService.Invalidate,
		r.localCache,
		model,
		dims,
		protocol,
	)

	embedder.OnProgress(func(completed, total int) {
		r.log.WithFields(logrus.Fields{"embedded": completed, "total": total}).
			Info("Embedding search index")
	})

	return embedder
}

func (r *Runtime) startRefresh(initialSig uint64) {
	r.wg.Add(1)

	go func() {
		defer r.wg.Done()

		ticker := time.NewTicker(exampleRefreshInterval)
		defer ticker.Stop()

		lastSig := initialSig

		for {
			select {
			case <-r.stop:
				return
			case <-ticker.C:
				model, dims, protocol := resolveModel(context.Background(), r.proxyService)
				if model != "" && embeddingSpaceChanged(r.builtModel, r.builtDims, r.builtProtocol, model, dims, protocol) {
					r.reindex(model, dims, protocol)
					lastSig = exampleSignature(resource.GetQueryExamples(r.moduleRegistry))

					continue
				}

				examples := resource.GetQueryExamples(r.moduleRegistry)

				sig := exampleSignature(examples)
				if sig == lastSig {
					continue
				}

				index, err := resource.NewExampleIndex(r.log, r.embedder, examples)
				if err != nil {
					r.log.WithError(err).Warn("Example index refresh failed; keeping previous index")

					continue
				}

				r.ExampleIndex.Swap(index)
				lastSig = sig

				r.log.Info("Example search index refreshed after example set change")
			}
		}
	}()
}

func (r *Runtime) reindex(model string, dims int, protocol embedding.Protocol) {
	if r.builtModel == "" {
		r.log.WithFields(logrus.Fields{"model": model, "dims": dims, "protocol": protocol}).
			Info("Activating semantic search; building index corpus")
		if protocol != embedding.ProtocolV3 {
			r.log.WithField("protocol", protocol).
				Warn("Task-typed retrieval requires v3 and stays inactive until v3 is negotiated")
		}
	} else {
		r.log.WithFields(logrus.Fields{
			"from": r.builtModel, "from_dims": r.builtDims,
			"from_protocol": r.builtProtocol,
			"to":            model, "to_dims": dims,
			"to_protocol": protocol,
		}).Warn("Proxy embedding space changed; re-indexing search corpus")
	}

	embedder := r.newEmbedder(model, dims, protocol)

	r.ExampleIndex.Swap(nil)

	if r.RunbookIndex != nil {
		r.RunbookIndex.Swap(nil)
	}

	if r.EIPIndex != nil {
		r.EIPIndex.Swap(nil)
	}

	if r.SpecsIndex != nil {
		r.SpecsIndex.Swap(nil)
	}

	if r.OperationIndex != nil {
		r.OperationIndex.Swap(nil)
	}

	allIndexesRebuilt := true

	if idx, err := resource.NewExampleIndex(r.log, embedder, resource.GetQueryExamples(r.moduleRegistry)); err != nil {
		r.log.WithError(err).Warn("Re-index: example index rebuild failed")

		allIndexesRebuilt = false
	} else {
		r.ExampleIndex.Swap(idx)
	}

	if r.RunbookIndex != nil && r.RunbookRegistry != nil {
		if idx, err := resource.NewRunbookIndex(r.log, embedder, r.RunbookRegistry.All()); err != nil {
			r.log.WithError(err).Warn("Re-index: runbook index rebuild failed")

			allIndexesRebuilt = false
		} else {
			r.RunbookIndex.Swap(idx)
		}
	}

	if r.EIPIndex != nil && r.EIPRegistry != nil {
		if idx, err := resource.NewEIPIndex(r.log, embedder, r.EIPRegistry.All()); err != nil {
			r.log.WithError(err).Warn("Re-index: EIP index rebuild failed")

			allIndexesRebuilt = false
		} else {
			r.EIPIndex.Swap(idx)
		}
	}

	if r.SpecsIndex != nil && r.SpecsRegistry != nil {
		if idx, err := resource.NewConsensusSpecIndex(r.log, embedder, r.SpecsRegistry.AllSpecs(), r.SpecsRegistry.AllConstants()); err != nil {
			r.log.WithError(err).Warn("Re-index: consensus spec index rebuild failed")

			allIndexesRebuilt = false
		} else {
			r.SpecsIndex.Swap(idx)
		}
	}

	if r.OperationIndex != nil {
		if idx, err := resource.NewOperationIndex(r.log, embedder, r.operations); err != nil {
			r.log.WithError(err).Warn("Re-index: operation index rebuild failed")

			allIndexesRebuilt = false
		} else {
			r.OperationIndex.Swap(idx)
		}
	}

	if !allIndexesRebuilt {
		r.log.WithField("model", model).
			Warn("Re-index incomplete; some indices failed to rebuild — will retry on the next tick")

		return
	}

	r.embedder = embedder
	r.builtModel = model
	r.builtDims = dims
	r.builtProtocol = protocol

	r.log.WithFields(logrus.Fields{"model": model, "dims": dims, "protocol": protocol}).Info("Re-index complete")
}

func embeddingSpaceChanged(
	builtModel string,
	builtDims int,
	builtProtocol embedding.Protocol,
	model string,
	dims int,
	protocol embedding.Protocol,
) bool {
	return model != builtModel || dims != builtDims || protocol != builtProtocol
}

func exampleSignature(categories map[string]types.ExampleCategory) uint64 {
	keys := make([]string, 0, len(categories))
	for key := range categories {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	h := fnv.New64a()

	for _, key := range keys {
		entries := make([]string, 0, len(categories[key].Examples))
		for _, ex := range categories[key].Examples {
			entries = append(entries, ex.Name+"\x00"+ex.Target)
		}

		sort.Strings(entries)

		_, _ = h.Write([]byte(key))

		for _, e := range entries {
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(e))
		}
	}

	return h.Sum64()
}
