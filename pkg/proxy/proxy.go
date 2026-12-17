package proxy

import (
	"context"
	"slices"

	"github.com/ethpandaops/panda/pkg/types"
)

// NoAuthToken is the sentinel RegisterToken returns when the proxy needs no
// bearer token (e.g. auth.mode=none). Callers must not send it as a credential.
const NoAuthToken = "none"

type Service interface {
	Start(ctx context.Context) error

	Stop(ctx context.Context) error

	URL() string

	Ready() bool

	RegisterToken() string

	Invalidate()

	RevokeToken()

	EmbeddingAvailable() bool
	EmbeddingModel() string
}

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
