package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEthNodeProxyRewrite(t *testing.T) {
	h := NewEthNodeHandler(logrus.New(), EthNodeConfig{Username: "user", Password: "pass"})
	for prefix, host := range map[string]string{"/beacon/mainnet/foo": "bn-foo.srv.mainnet.ethpandaops.io", "/beacon/mainnet/lb": "bn.mainnet.ethpandaops.io", "/execution/mainnet/foo": "rpc-foo.srv.mainnet.ethpandaops.io", "/execution/mainnet/lb": "rpc.mainnet.ethpandaops.io"} {
		checkCredentialRelay(t, h, h.getOrCreateProxy(host), prefix, host)
	}
}

func checkCredentialRelay(t *testing.T, h http.Handler, proxy *httputil.ReverseProxy, prefix, host string) {
	t.Helper()
	upstream := &devnetUpstream{}
	proxy.Transport = upstream
	req := httptest.NewRequest(http.MethodPost, prefix+"/api/check", nil)
	req.Header.Set("Authorization", "Bearer caller")
	req.RemoteAddr = "203.0.113.11:4444"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, upstream.seen, 1)
	out := upstream.seen[0]
	assert.Equal(t, "https://"+host+"/api/check", out.URL.String())
	assert.Equal(t, host, out.Host)
	user, password, ok := out.BasicAuth()
	require.True(t, ok)
	assert.Equal(t, "user", user)
	assert.Equal(t, "pass", password)
	assert.Equal(t, "203.0.113.11", out.Header.Get("X-Forwarded-For"))
}
