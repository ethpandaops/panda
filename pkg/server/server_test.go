package server

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/resource"
)

func TestLocalServerRefusesWebPagesButNotItsClients(t *testing.T) {
	transport := &recordingTransport{body: `{"ok":true}`, contentType: "application/json"}
	svc := devnetTestService(t, transport, devnetTestUpgradoor, devnetTestToken)
	svc.resourceRegistry = resource.NewRegistry(svc.log)
	testTrustedListener(svc).BaseURL = "http://panda.example.test:2480"
	testTrustedListener(svc).AllowedHosts = []string{"Host.Docker.Internal"}

	srv := httptest.NewServer(localMCPHandler(svc))
	t.Cleanup(srv.Close)

	_, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	require.NoError(t, err)

	const (
		resume = "/api/v2/operations/devnet.request"
		mint   = "/api/v2/operations/devnet.token"
	)

	send := func(method, path, host, contentType string, header map[string]string) int {
		t.Helper()

		body := `{"args":{"network":"devnet-2","service":"upgradoor","method":"POST","path":"/api/v1/actions/resume","body":{"rollout":"r-1"}}}`
		if path == mint {
			body = `{"args":{"network":"devnet-2"}}`
		}

		req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		require.NoError(t, err)

		req.Host = host
		req.Header.Set("Content-Type", contentType)

		for name, value := range header {
			req.Header.Set(name, value)
		}

		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()

		return resp.StatusCode
	}

	for name, tc := range map[string]struct {
		method, path, host string
		header             map[string]string
	}{
		"cross-site form post": {
			method: http.MethodPost, path: resume, host: "127.0.0.1:" + port,
			header: map[string]string{"Origin": "https://attacker.example", "Sec-Fetch-Site": "cross-site"},
		},
		"cross-site post from a browser without Sec-Fetch-Site": {
			method: http.MethodPost, path: resume, host: "localhost:" + port,
			header: map[string]string{"Origin": "https://attacker.example"},
		},
		"page on another local port": {
			method: http.MethodPost, path: resume, host: "localhost:" + port,
			header: map[string]string{"Origin": "http://localhost:8000", "Sec-Fetch-Site": "same-site"},
		},
		"page that points its own name at 127.0.0.1": {
			method: http.MethodPost, path: resume, host: "attacker.example:" + port,
			header: map[string]string{"Origin": "http://attacker.example:" + port, "Sec-Fetch-Site": "same-origin"},
		},
		"read by such a page":                   {method: http.MethodGet, path: "/api/v1/infrastructure", host: "attacker.example:" + port},
		"name that only ends in an allowed one": {method: http.MethodPost, path: resume, host: "evil-localhost:" + port},
		"cross-site token mint": {
			method: http.MethodPost, path: mint, host: "127.0.0.1:" + port,
			header: map[string]string{"Origin": "https://attacker.example", "Sec-Fetch-Site": "cross-site"},
		},
		"token mint read by a page that points its own name at 127.0.0.1": {
			method: http.MethodPost, path: mint, host: "attacker.example:" + port,
			header: map[string]string{"Origin": "http://attacker.example:" + port, "Sec-Fetch-Site": "same-origin"},
		},
	} {
		assert.Equal(t, http.StatusForbidden, send(tc.method, tc.path, tc.host, "text/plain", tc.header), name)
	}

	assert.Equal(t, http.StatusMethodNotAllowed, send(http.MethodGet, mint, "127.0.0.1:"+port, "text/plain",
		map[string]string{"Sec-Fetch-Site": "cross-site"}), "a page's <img> or prefetch cannot mint a token")

	assert.Zero(t, transport.calls, "no refused request reaches the proxy")

	for name, tc := range map[string]struct {
		host   string
		header map[string]string
	}{
		"panda at 127.0.0.1":         {host: "127.0.0.1:" + port},
		"panda at localhost":         {host: "localhost:" + port},
		"panda at [::1]":             {host: "[::1]:" + port},
		"panda at base_url":          {host: "panda.example.test:2480"},
		"panda at an allowed host":   {host: "host.docker.internal:" + port},
		"panda at another address":   {host: "10.0.0.7:" + port},
		"the server's own page":      {host: "localhost:" + port, header: map[string]string{"Origin": "http://localhost:" + port, "Sec-Fetch-Site": "same-origin"}},
		"a URL typed in the browser": {host: "localhost:" + port, header: map[string]string{"Sec-Fetch-Site": "none"}},
	} {
		calls := transport.calls

		assert.Equal(t, http.StatusOK, send(http.MethodPost, resume, tc.host, "application/json", tc.header), name)
		assert.Equal(t, calls+1, transport.calls, name)
	}

	assert.Equal(t, "/devnet/upgradoor/pq-devnet-2/api/v1/actions/resume", transport.last.URL.Path)

	calls := transport.calls
	send(http.MethodPost, mint, "localhost:"+port, "application/json", nil)
	assert.Equal(t, calls+1, transport.calls, "panda devnets token reaches the proxy")
	assert.Equal(t, "/devnet/token/pq-devnet-2", transport.last.URL.Path)
}

func TestServerDoesNotFollowNetworkServiceRedirects(t *testing.T) {
	t.Parallel()

	var reached atomic.Int32

	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Add(1)
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	t.Cleanup(internal.Close)

	log := logrus.New()
	log.SetOutput(io.Discard)

	built, ok := NewService(log, config.ServerConfig{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil).(*service)
	require.True(t, ok)

	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, internal.URL+"/api/v1/infrastructure", status)
		}))
		t.Cleanup(upstream.Close)

		svc := fakeService(t, nil, false)
		svc.httpClient = built.httpClient
		svc.cartographoorClient = fakeCartographoor{networks: map[string]discovery.Network{"testnet": {ServiceURLs: &discovery.ServiceURLs{Dora: upstream.URL}}}}

		_, err := runAsOperator(svc, operations.DoraGetSlot.ID, `{"network": "testnet", "slot_or_hash": "1"}`)
		require.Error(t, err, "redirect %d", status)
	}

	assert.Zero(t, reached.Load(), "a redirect from a network service reached another server")
}

func TestLocalServerAnswersAServiceNameOnlyWhenAllowed(t *testing.T) {
	const serviceName = "panda.example.svc.cluster.local"

	get := func(allowedHosts ...string) int {
		t.Helper()

		svc := devnetTestService(t, &recordingTransport{})
		svc.resourceRegistry = resource.NewRegistry(svc.log)
		testTrustedListener(svc).BaseURL = "https://panda.example.test"
		testTrustedListener(svc).AllowedHosts = allowedHosts

		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		req.Host = serviceName + ":2480"

		rec := httptest.NewRecorder()
		localMCPHandler(svc).ServeHTTP(rec, req)

		return rec.Code
	}

	assert.Equal(t, http.StatusForbidden, get(), "a service name that only DNS gives the server is refused")
	assert.Equal(t, http.StatusOK, get(serviceName), "listing it, without the port, lets clients in the cluster through")
}
