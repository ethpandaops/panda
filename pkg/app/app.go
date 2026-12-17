package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/cartographoor"
	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/proxy"

	datasetsmodule "github.com/ethpandaops/panda/datasets"
	benchmarkoormodule "github.com/ethpandaops/panda/modules/benchmarkoor"
	blockarchivemodule "github.com/ethpandaops/panda/modules/block_archive"
	cbtmodule "github.com/ethpandaops/panda/modules/cbt"
	clickhousemodule "github.com/ethpandaops/panda/modules/clickhouse"
	devnetmodule "github.com/ethpandaops/panda/modules/devnet"
	doramodule "github.com/ethpandaops/panda/modules/dora"
	ethnodemodule "github.com/ethpandaops/panda/modules/ethnode"
	evmmodule "github.com/ethpandaops/panda/modules/evm"
	forkymodule "github.com/ethpandaops/panda/modules/forky"
	prometheusmodule "github.com/ethpandaops/panda/modules/prometheus"
	tracoormodule "github.com/ethpandaops/panda/modules/tracoor"
)

const embeddedLocalProxyName = "local"

const localProxyDiscoveryInterval = 5 * time.Second

type App struct {
	log logrus.FieldLogger
	cfg *config.Config

	ModuleRegistry *module.Registry
	ProxyClient    proxy.Client
	LocalProxy     proxy.Server
	Cartographoor  cartographoor.CartographoorClient

	observersMu        sync.Mutex
	discoveryObservers []func()
}

func New(log logrus.FieldLogger, cfg *config.Config) *App {
	return &App{
		log: log.WithField("component", "app"),
		cfg: cfg,
	}
}

func (a *App) Config() *config.Config {
	return a.cfg
}

func (a *App) Build(ctx context.Context) error {
	a.log.Info("Building application dependencies")

	moduleReg := a.registerModules()
	a.ModuleRegistry = moduleReg

	proxyClient, err := a.buildProxyClient(ctx, a.notifyDiscoveryObservers)
	if err != nil {
		_ = a.stop(ctx)

		return fmt.Errorf("building proxy client: %w", err)
	}

	if err := proxyClient.Start(ctx); err != nil {
		_ = a.stop(ctx)

		return fmt.Errorf("starting proxy client: %w", err)
	}

	a.ProxyClient = proxyClient
	a.log.WithField("url", proxyClient.URL()).Info("Proxy client connected")

	if err := a.initModules(); err != nil {
		_ = a.stop(ctx)

		return fmt.Errorf("initializing modules: %w", err)
	}

	if err := a.ModuleRegistry.StartAll(ctx); err != nil {
		_ = a.stop(ctx)

		return fmt.Errorf("starting modules: %w", err)
	}

	a.log.Info("All modules started")

	cartographoorClient := cartographoor.NewCartographoorClient(a.log, cartographoor.CartographoorConfig{
		URL:      cartographoor.DefaultCartographoorURL,
		CacheTTL: cartographoor.DefaultCacheTTL,
		Timeout:  cartographoor.DefaultHTTPTimeout,
	})

	if err := cartographoorClient.Start(ctx); err != nil {
		_ = a.stop(ctx)

		return fmt.Errorf("starting cartographoor client: %w", err)
	}

	a.Cartographoor = cartographoorClient
	a.log.Info("Cartographoor client started")

	a.injectCartographoorClient()

	return nil
}

func (a *App) Stop(ctx context.Context) error {
	return a.stop(ctx)
}

func (a *App) stop(ctx context.Context) error {
	var errs []error

	if a.Cartographoor != nil {
		if err := a.Cartographoor.Stop(); err != nil {
			errs = append(errs, fmt.Errorf("stopping cartographoor client: %w", err))
		}
	}

	if a.ModuleRegistry != nil {
		a.ModuleRegistry.StopAll(ctx)
	}

	if a.ProxyClient != nil {
		if err := a.ProxyClient.Stop(ctx); err != nil {
			errs = append(errs, fmt.Errorf("stopping proxy client: %w", err))
		}
	}

	if a.LocalProxy != nil {
		_ = a.LocalProxy.Stop(ctx)
	}

	return errors.Join(errs...)
}

func (a *App) registerModules() *module.Registry {
	reg := module.NewRegistry(a.log)

	reg.Add(benchmarkoormodule.New())
	reg.Add(blockarchivemodule.New())
	reg.Add(cbtmodule.New())
	reg.Add(clickhousemodule.New())
	reg.Add(datasetsmodule.New())
	reg.Add(devnetmodule.New())
	reg.Add(doramodule.New())
	reg.Add(ethnodemodule.New())
	reg.Add(evmmodule.New())
	reg.Add(forkymodule.New())
	reg.Add(prometheusmodule.New())
	reg.Add(tracoormodule.New())

	return reg
}

func (a *App) initModules() error {
	reg := a.ModuleRegistry

	for _, name := range reg.All() {
		if err := reg.InitModule(name, nil); err != nil {
			if errors.Is(err, module.ErrNoValidConfig) {
				a.log.WithField("module", name).Debug("Module has no valid config, skipping")

				continue
			}

			return fmt.Errorf("initializing module %q: %w", name, err)
		}
	}

	a.log.WithField("initialized_count", len(reg.Initialized())).Info("Module registry built")

	return nil
}

func (a *App) buildProxyClient(ctx context.Context, onDiscover func()) (proxy.Client, error) {
	proxyConfigs := a.cfg.Proxies
	if len(proxyConfigs) == 0 && strings.TrimSpace(a.cfg.Proxy.URL) != "" {
		proxyConfigs = []config.ProxyConfig{a.cfg.Proxy}
	}

	routes := make([]proxy.ClientRoute, 0, len(proxyConfigs)+1)
	for _, proxyCfg := range proxyConfigs {
		clientCfg := a.proxyClientConfig(proxyCfg, onDiscover)
		routes = append(routes, proxy.ClientRoute{
			Name:   proxyCfg.Name,
			Client: proxy.NewClient(a.log, clientCfg),
		})
	}

	localRoute, err := a.startLocalProxyRoute(ctx, onDiscover)
	if err != nil {
		return nil, err
	}
	if localRoute != nil {
		routes = append(routes, *localRoute)
	}

	return proxy.NewRouter(a.log, routes), nil
}

func (a *App) proxyClientConfig(proxyCfg config.ProxyConfig, onDiscover func()) proxy.ClientConfig {
	cfg := proxy.ClientConfig{
		Name:       proxyCfg.Name,
		URL:        proxyCfg.URL,
		OnDiscover: onDiscover,
	}

	if proxyCfg.Auth == nil {
		return cfg
	}

	cfg.IssuerURL = proxyCfg.ResolvedAuthIssuerURL()
	cfg.ClientID = proxyCfg.Auth.ClientID
	cfg.Resource = proxyCfg.ResolvedAuthResource()
	cfg.RefreshTokenTTL = proxyCfg.Auth.RefreshTokenTTL
	cfg.AuthMode = strings.TrimSpace(proxyCfg.Auth.Mode)
	cfg.Username = strings.TrimSpace(proxyCfg.Auth.Username)
	cfg.Password = proxyCfg.Auth.Password

	return cfg
}

func (a *App) startLocalProxyRoute(ctx context.Context, onDiscover func()) (*proxy.ClientRoute, error) {
	if a.cfg.Hosted != nil || !a.cfg.LocalProxy.IsEnabled() {
		a.log.Debug("Embedded local proxy disabled")

		return nil, nil
	}

	cfg := a.localProxyServerConfig()
	localProxy, err := proxy.NewServer(a.log, cfg)
	if err != nil {
		return nil, fmt.Errorf("creating embedded local proxy: %w", err)
	}

	if err := localProxy.Start(ctx); err != nil {
		return nil, fmt.Errorf("starting embedded local proxy: %w", err)
	}

	a.LocalProxy = localProxy
	a.log.WithField("url", localProxy.URL()).Info("Embedded local proxy started")

	return &proxy.ClientRoute{
		Name:  embeddedLocalProxyName,
		Local: true,
		Client: proxy.NewClient(a.log, proxy.ClientConfig{
			Name:              embeddedLocalProxyName,
			URL:               localProxy.URL(),
			OnDiscover:        onDiscover,
			DiscoveryInterval: localProxyDiscoveryInterval,
		}),
	}, nil
}

func (a *App) localProxyServerConfig() proxy.ServerConfig {
	clickhouse := make([]proxy.ClickHouseClusterConfig, 0, len(a.cfg.LocalProxy.ClickHouse))
	for _, item := range a.cfg.LocalProxy.ClickHouse {
		contains := make([]proxy.DatasetBindingConfig, 0, len(item.Contains))
		for _, b := range item.Contains {
			contains = append(contains, proxy.DatasetBindingConfig{
				Dataset: b.Dataset,
				Params:  b.Params,
				Notes:   b.Notes,
			})
		}

		clickhouse = append(clickhouse, proxy.ClickHouseClusterConfig{
			BaseDatasourceConfig: proxy.BaseDatasourceConfig{
				Name:        item.Name,
				Description: item.Description,
			},
			Host:                 item.Host,
			Port:                 item.Port,
			Database:             item.Database,
			Username:             item.Username,
			Password:             item.Password,
			Secure:               item.Secure,
			Autodiscover:         item.Autodiscover,
			AutodiscoverInterval: item.AutodiscoverInterval,
			Contains:             contains,
		})
	}

	return proxy.ServerConfig{
		Server: proxy.HTTPServerConfig{
			ListenAddr: "127.0.0.1:0",
		},
		Auth: proxy.AuthConfig{
			Mode: proxy.AuthModeNone,
		},
		ClickHouse: clickhouse,
	}
}

func (a *App) notifyDiscoveryObservers() {
	a.observersMu.Lock()
	observers := a.discoveryObservers
	a.observersMu.Unlock()

	for _, observe := range observers {
		observe()
	}
}

func (a *App) AddDiscoveryObserver(observe func()) {
	if observe == nil {
		return
	}

	a.observersMu.Lock()
	a.discoveryObservers = append(a.discoveryObservers, observe)
	a.observersMu.Unlock()
}

func (a *App) injectCartographoorClient() {
	for _, ext := range a.ModuleRegistry.Initialized() {
		a.injectCartographoorClientInto(ext)
	}
}

func (a *App) injectCartographoorClientInto(ext module.Module) {
	if a.Cartographoor == nil {
		return
	}

	if aware, ok := ext.(module.CartographoorAware); ok {
		aware.SetCartographoorClient(a.Cartographoor)
		a.log.WithField("module", ext.Name()).Debug("Injected cartographoor client into module")
	}
}
