package app

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/config"
)

func TestEmbeddedProxyAccess(t *testing.T) {
	a := New(logrus.New(), &config.Config{
		LocalProxy: config.LocalProxyConfig{
			ClickHouse: []config.LocalProxyClickHouseConfig{
				{Name: "test", Host: "localhost", Port: 8123, Database: "default"},
			},
		},
	})
	route, err := a.startLocalProxyRoute(t.Context(), nil)
	require.NoError(t, err)
	require.NotNil(t, route)
	defer func() { require.NoError(t, a.LocalProxy.Stop(t.Context())) }()

	endpoint, err := url.Parse(a.LocalProxy.URL())
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", endpoint.Hostname())

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, endpoint.JoinPath("datasources").String(), nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)
}
