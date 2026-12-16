// Package proxy provides the credential proxy for server-side upstream access.
// The proxy holds datasource credentials and serves raw credentialed routes.
package proxy

import (
	"context"
	"slices"

	"github.com/ethpandaops/panda/pkg/types"
)

// NoAuthToken is the sentinel RegisterToken returns when the proxy needs no
// bearer token (e.g. auth.mode=none). Callers must not send it as a credential.
const NoAuthToken = "none"

// Service is the credential proxy service interface.
// This is implemented by both Client (for connecting to a proxy)
// and directly by the proxy Server.
type Service interface {
	// Start starts the service.
	Start(ctx context.Context) error

	// Stop stops the service.
	Stop(ctx context.Context) error

	// URL returns the proxy URL.
	URL() string

	// Ready reports whether the proxy layer has completed at least one
	// successful datasource discovery. Until then there are no datasources to
	// serve, so server readiness should be gated on it.
	Ready() bool

	// RegisterToken returns the current access token for server-to-proxy
	// requests, or NoAuthToken when no bearer token is required.
	RegisterToken() string

	// Invalidate drops the cached access token so the next RegisterToken
	// obtains a fresh one. Callers use it on a 401/403 before retrying.
	Invalidate()

	// RevokeToken is a no-op for client-managed bearer tokens.
	RevokeToken()

	// EmbeddingAvailable returns true if the proxy has embedding configured.
	EmbeddingAvailable() bool
	// EmbeddingModel returns the configured legacy embedding model name.
	EmbeddingModel() string
}

// All returns every datasource in the response, typed and tagged with
// proxyName. Ethereum node access is one datasource named "ethnode".
func (d DatasourcesResponse) All(proxyName string) []types.DatasourceInfo {
	all := slices.Concat(
		normalizeInfo("clickhouse", d.ClickHouseInfo, proxyName),
		normalizeInfo("prometheus", d.PrometheusInfo, proxyName),
		normalizeInfo("benchmarkoor", d.BenchmarkoorInfo, proxyName),
		normalizeInfo("devnet", d.DevnetInfo, proxyName),
	)

	if d.EthNodeAvailable {
		all = append(all, types.DatasourceInfo{Type: "ethnode", Name: "ethnode", ProxyName: proxyName})
	}

	return all
}
