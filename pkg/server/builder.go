package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"strings"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/app"
	"github.com/ethpandaops/panda/pkg/cartographoor"
	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/consensusspecs"
	"github.com/ethpandaops/panda/pkg/eips"
	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/resource"
	"github.com/ethpandaops/panda/pkg/searchruntime"
	"github.com/ethpandaops/panda/pkg/searchsvc"
	"github.com/ethpandaops/panda/pkg/serverapi"
	"github.com/ethpandaops/panda/pkg/types"
	"github.com/ethpandaops/panda/runbooks"
	"github.com/ethpandaops/panda/web"
)

// Dependencies contains all the services required to run the MCP server.
type Dependencies struct {
	Logger           logrus.FieldLogger
	Config           *config.Config
	ResourceRegistry resource.Registry
	ProxyAuth        *serverapi.ProxyAuthMetadataResponse
}

// Builder constructs and wires all dependencies for the MCP server.
type Builder struct {
	log logrus.FieldLogger
	cfg *config.Config
}

// NewBuilder creates a new server builder.
func NewBuilder(log logrus.FieldLogger, cfg *config.Config) *Builder {
	return &Builder{
		log: log.WithField("component", "builder"),
		cfg: cfg,
	}
}

// Build constructs all dependencies and returns the server service.
func (b *Builder) Build(ctx context.Context) (Service, error) {
	b.log.Info("Building MCP server dependencies")

	// Build shared application components (modules, proxy, search indices).
	application := app.New(b.log, b.cfg)
	if err := application.Build(ctx); err != nil {
		return nil, err
	}

	searchRuntime, err := searchruntime.Build(ctx, b.log, application.ModuleRegistry, application.ProxyClient, b.cfg.Storage.CacheDir, b.cfg.ConsensusSpecs, operationDocs())
	if err != nil {
		_ = application.Stop(ctx)
		return nil, fmt.Errorf("building search runtime: %w", err)
	}

	// searchruntime returns concrete typed pointers that are nil when semantic
	// search is disabled (e.g. the proxy's embedding service is unavailable).
	// Pass true nil interfaces so searchsvc's nil-guards return a clean
	// "not available" error instead of panicking on a typed-nil receiver.
	var exampleIdx searchsvc.ExampleSearcher
	if searchRuntime.ExampleIndex != nil {
		exampleIdx = searchRuntime.ExampleIndex
	}
	var runbookIdx searchsvc.RunbookSearcher
	if searchRuntime.RunbookIndex != nil {
		runbookIdx = searchRuntime.RunbookIndex
	}
	var eipIdx searchsvc.EIPSearcher
	if searchRuntime.EIPIndex != nil {
		eipIdx = searchRuntime.EIPIndex
	}
	var specsIdx searchsvc.SpecsSearcher
	if searchRuntime.SpecsIndex != nil {
		specsIdx = searchRuntime.SpecsIndex
	}

	searchSvc := searchsvc.New(
		exampleIdx,
		application.ModuleRegistry,
		runbookIdx,
		searchRuntime.RunbookRegistry,
		eipIdx,
		searchRuntime.EIPRegistry,
		specsIdx,
		searchRuntime.SpecsRegistry,
	)

	// Modules and resources act as each request's caller through the service,
	// which is built below and serves no request before Build returns.
	var built *service

	caller := module.Caller{
		Datasources: func(ctx context.Context) ([]types.DatasourceInfo, error) {
			return built.callerDatasources(ctx)
		},
		ClickHouseQuery: func(ctx context.Context, datasource, sql string, params url.Values) ([]byte, error) {
			return built.callerClickHouseQuery(ctx, datasource, sql, params)
		},
	}

	application.ModuleRegistry.SetCaller(caller)

	// Create resource registry and register resources (MCP-server-specific).
	resourceReg := b.buildResourceRegistry(
		application.Cartographoor,
		application.ModuleRegistry,
		caller,
		searchRuntime.RunbookRegistry,
		searchRuntime.EIPRegistry,
		searchRuntime.SpecsRegistry,
	)

	// Activate semantic search on the next discovery once the proxy advertises
	// embedding — e.g. the server started before `panda auth login` completed, so
	// embedding was unavailable at build time. Without this, search stays disabled
	// until a manual restart.
	application.AddDiscoveryObserver(searchRuntime.OnDiscover)

	cleanup := func(stopCtx context.Context) error {
		var errs []error

		// Stop the app (and with it, every proxy client's background discovery
		// goroutine) before closing the search runtime. application.Stop joins
		// those goroutines rather than merely signaling them, so once it
		// returns no discovery tick can still be in flight to call OnDiscover
		// while searchRuntime.Close is waiting for its own goroutines to drain.
		if err := application.Stop(stopCtx); err != nil {
			errs = append(errs, err)
		}

		if err := searchRuntime.Close(); err != nil {
			errs = append(errs, err)
		}

		return errors.Join(errs...)
	}

	// Resolve proxy auth metadata once so the server's credential controller
	// uses the exact same issuer/client/resource — and therefore the exact same
	// on-disk credential file — as the proxy client's token source.
	proxyAuthMeta := buildProxyAuthMetadata(b.cfg)
	credentials := newCredentialController(b.log, proxyAuthMeta)
	if credentials != nil && application.ProxyClient != nil {
		credentials.discover = application.ProxyClient.Discover
	}

	var hostedSvc *hosted.Service

	if b.cfg.Hosted != nil {
		dist, err := fs.Sub(web.Dist, "dist")
		if err != nil {
			_ = cleanup(ctx)

			return nil, err
		}

		hostedSvc, err = hosted.New(ctx, *b.cfg.Hosted, hosted.Options{Log: b.log, ProxyURL: b.cfg.Proxy.URL, ProxyAudience: b.cfg.Proxy.DelegationAudience, Web: dist})
		if err != nil {
			_ = cleanup(ctx)

			return nil, fmt.Errorf("starting hosted mode: %w", err)
		}

		stopDeps := cleanup
		cleanup = func(stopCtx context.Context) error {
			hostedSvc.Close()

			return stopDeps(stopCtx)
		}
	}

	svc := NewService(
		b.log,
		b.cfg.Server,
		resourceReg,
		searchSvc,
		application.ProxyClient,
		application.ModuleRegistry,
		application.Cartographoor,
		searchRuntime.SpecsRegistry,
		searchRuntime.RunbookRegistry,
		proxyAuthMeta,
		credentials,
		cleanup,
	)

	built = svc.(*service)

	if searchRuntime.OperationIndex != nil {
		built.operationIndex = searchRuntime.OperationIndex
	}

	if hostedSvc != nil {
		built.hosted = hostedSvc
		built.delegatedHeaders = hosted.ProxyHeaders
		built.delegationAudiences = make(map[string]string, len(b.cfg.Proxies))

		for _, p := range b.cfg.Proxies {
			if aud := strings.TrimSpace(p.DelegationAudience); aud != "" {
				built.delegationAudiences[strings.TrimRight(p.URL, "/")] = aud
			}
		}
	}

	return svc, nil
}

func buildProxyAuthMetadata(cfg *config.Config) *serverapi.ProxyAuthMetadataResponse {
	if cfg == nil || cfg.Proxy.Auth == nil {
		return &serverapi.ProxyAuthMetadataResponse{}
	}

	mode := strings.TrimSpace(cfg.Proxy.Auth.Mode)
	if mode == "" {
		mode = "oauth"
	}

	// Resolve issuer/resource via the shared helpers so the metadata (and the
	// credential controller built from it) keys on the exact same credential
	// file as the proxy client's token source.
	issuerURL := cfg.Proxy.ResolvedAuthIssuerURL()

	// client_credentials is a server-side service-account flow; there is no
	// human auth flow for `panda auth login` to drive against it.
	if mode == "client_credentials" {
		return &serverapi.ProxyAuthMetadataResponse{Mode: mode}
	}

	return &serverapi.ProxyAuthMetadataResponse{
		Enabled:   issuerURL != "" && cfg.Proxy.Auth.ClientID != "",
		Mode:      mode,
		IssuerURL: issuerURL,
		ClientID:  cfg.Proxy.Auth.ClientID,
		Resource:  cfg.Proxy.ResolvedAuthResource(),
	}
}

// buildResourceRegistry creates and populates the resource registry.
func (b *Builder) buildResourceRegistry(
	cartographoorClient cartographoor.CartographoorClient,
	moduleReg *module.Registry,
	caller module.Caller,
	runbookReg *runbooks.Registry,
	eipReg *eips.Registry,
	specsReg *consensusspecs.Registry,
) resource.Registry {
	reg := resource.NewRegistry(b.log)

	resource.RegisterDatasourcesResources(b.log, reg, caller.Datasources)

	// Register networks resources.
	resource.RegisterNetworksResources(b.log, reg, cartographoorClient)

	// Register getting-started resource.
	resource.RegisterGettingStartedResources(b.log, reg)

	// Register module-specific resources (e.g., clickhouse://tables/{cluster}).
	for _, ext := range moduleReg.Initialized() {
		provider, ok := ext.(module.ResourceProvider)
		if !ok {
			continue
		}

		if err := provider.RegisterResources(b.log, reg); err != nil {
			b.log.WithError(err).WithField("module", ext.Name()).Warn("Failed to register module resources")
		}
	}

	// Register ref-based content readers for search results.
	if runbookReg != nil || eipReg != nil || specsReg != nil {
		resource.RegisterRefResources(b.log, reg, runbookReg, eipReg, specsReg)
	}

	staticCount := len(reg.ListStatic())
	templateCount := len(reg.ListTemplates())

	b.log.WithFields(logrus.Fields{
		"static_count":   staticCount,
		"template_count": templateCount,
	}).Info("Resource registry built")

	return reg
}
