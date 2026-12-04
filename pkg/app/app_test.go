package app

import (
	"testing"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/proxy"
)

func TestLocalProxyServerConfigMapsAutodiscover(t *testing.T) {
	t.Parallel()

	enabled := true
	app := New(logrus.New(), &config.Config{
		LocalProxy: config.LocalProxyConfig{
			Enabled: &enabled,
			ClickHouse: []config.LocalProxyClickHouseConfig{
				{
					Name:                 "local-kurtosis",
					Description:          "Custom local Kurtosis datasource",
					Host:                 "localhost",
					Port:                 18123,
					Database:             "otel",
					Username:             "default",
					Password:             "secret",
					Secure:               true,
					Autodiscover:         true,
					AutodiscoverInterval: 15 * time.Second,
				},
			},
		},
	})

	cfg := app.localProxyServerConfig()

	if got := cfg.Server.ListenAddr; got != "127.0.0.1:0" {
		t.Fatalf("ListenAddr = %q, want 127.0.0.1:0", got)
	}
	if got := cfg.Auth.Mode; got != proxy.AuthModeNone {
		t.Fatalf("Auth mode = %q, want none", got)
	}
	if len(cfg.ClickHouse) != 1 {
		t.Fatalf("ClickHouse length = %d, want 1", len(cfg.ClickHouse))
	}

	got := cfg.ClickHouse[0]
	if got.Name != "local-kurtosis" || got.Host != "localhost" || got.Port != 18123 ||
		got.Description != "Custom local Kurtosis datasource" || got.Database != "otel" ||
		got.Username != "default" || got.Password != "secret" || !got.Secure ||
		!got.Autodiscover || got.AutodiscoverInterval != 15*time.Second {
		t.Fatalf("ClickHouse config = %#v, want mapped local proxy config", got)
	}
}
