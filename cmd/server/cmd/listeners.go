package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"strconv"
	"strings"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/clusters"
	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/server"
	"github.com/ethpandaops/panda/web"
)

func composeListeners(ctx context.Context, log logrus.FieldLogger, cfg *config.Config) (server.Listeners, func(), error) {
	if cfg.Hosted.IsZero() {
		if cfg.Server.OperatorAddress != "" {
			return server.Listeners{}, nil, errors.New("server.operator_address needs a hosted section: without one, the server's own listener already answers its operator")
		}

		return server.Listeners{Trusted: &server.TrustedListener{
			Host:         cfg.Server.Host,
			Port:         cfg.Server.Port,
			BaseURL:      cfg.Server.BaseURL,
			AllowedHosts: cfg.Server.AllowedHosts,
		}}, func() {}, nil
	}

	trusted, err := validateHostedConfig(cfg)
	if err != nil {
		return server.Listeners{}, nil, err
	}

	var hostedCfg hosted.Config
	if err := config.DecodeSection(&cfg.Hosted, &hostedCfg); err != nil {
		return server.Listeners{}, nil, fmt.Errorf("hosted: %w", err)
	}

	dist, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		return server.Listeners{}, nil, err
	}

	identity, err := hosted.New(ctx, hostedCfg, hosted.Options{
		Log:           log,
		ProxyURL:      cfg.Proxy.URL,
		ProxyAudience: cfg.Proxy.DelegationAudience,
		Web:           dist,
	})
	if err != nil {
		return server.Listeners{}, nil, fmt.Errorf("starting hosted mode: %w", err)
	}

	var runner *clusters.Runner
	if hostedCfg.Clusters != nil {
		runner = clusters.New(log, *hostedCfg.Clusters, cfg.Storage.CacheDir)

		go runner.Prepare(ctx)
	}

	public := &server.PublicListener{
		Host:     cfg.Server.Host,
		Port:     cfg.Server.Port,
		URL:      identity.BaseURL(),
		Identity: identity,
		Clusters: runner,
	}

	return server.Listeners{Trusted: trusted, Public: public}, identity.Close, nil
}

func validateHostedConfig(cfg *config.Config) (*server.TrustedListener, error) {
	var errs []error

	if cfg.LocalProxy.IsEnabled() {
		errs = append(errs, errors.New("hosted needs local_proxy.enabled: false; agents may only reach datasources through a proxy that checks their delegation"))
	}

	if len(cfg.Proxies) == 0 || strings.TrimSpace(cfg.Proxies[0].DelegationAudience) == "" {
		errs = append(errs, errors.New("hosted needs proxies[0].delegation_audience: people's access is read from the first proxy"))
	}

	trusted, err := operatorListener(cfg.Server.OperatorAddress)
	if err != nil {
		errs = append(errs, fmt.Errorf("server.operator_address: %w", err))
	}

	return trusted, errors.Join(errs...)
}

func operatorListener(address string) (*server.TrustedListener, error) {
	if address == "" {
		return nil, nil
	}

	host, rawPort, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("%q is not host:port", address)
	}

	port, err := strconv.Atoi(rawPort)
	if err != nil || port <= 0 || port > 65535 {
		return nil, fmt.Errorf("%q has no valid port", address)
	}

	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("%q is not a loopback IP address, such as 127.0.0.1 or [::1]; the operator listener answers without credentials", address)
	}

	return &server.TrustedListener{Host: host, Port: port}, nil
}
