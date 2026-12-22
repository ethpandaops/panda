package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
	"github.com/ethpandaops/panda/pkg/resource"
	"github.com/ethpandaops/panda/pkg/types"
)

var devnetTestSpamoor = types.DatasourceInfo{
	Type: "devnet", Name: "spamoor", Metadata: map[string]string{"domain_suffix": "ethpandaops.io"},
}

var devnetTestUpgradoor = types.DatasourceInfo{
	Type: "devnet", Name: "upgradoor", Metadata: map[string]string{"domain_suffix": "ethpandaops.io"},
}

func devnetTestService(t *testing.T, transport http.RoundTripper, relayed ...types.DatasourceInfo) *service {
	t.Helper()

	svc := testRoutingService(t, transport, []proxy.ClientRoute{{
		Name:   "hosted",
		Client: &routingProxyClient{url: "https://hosted.proxy", token: "hosted-token", devnet: relayed},
	}})
	svc.cartographoorClient = tracoorOperationCartographoor{networks: map[string]discovery.Network{
		// Cartographoor names need not match the DNS label.
		"focil-devnet-2": {ServiceURLs: &discovery.ServiceURLs{
			Spamoor:   "https://spamoor.heze-devnet-2.ethpandaops.io",
			Assertoor: "https://assertoor.heze-devnet-2.ethpandaops.io",
		}},
		"odd-devnet": {ServiceURLs: &discovery.ServiceURLs{Spamoor: "https://spammer.odd.example.com"}},
		"devnet-2": {Status: "active", ServiceURLs: &discovery.ServiceURLs{
			Upgradoor: "https://upgradoor.pq-devnet-2.ethpandaops.io",
		}},
		"mainnet": {ServiceURLs: &discovery.ServiceURLs{Dora: "https://dora.ethpandaops.io"}},
	}}

	return svc
}

func postDevnetOperation(svc *service, operation, args string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/operations/"+operation, strings.NewReader(`{"args":`+args+`}`))
	rec := httptest.NewRecorder()
	svc.handleDevnetOperation(operation, rec, req)

	return rec
}

func TestDevnetLabel(t *testing.T) {
	tests := []struct {
		url, service, want string
		wantErr            bool
	}{
		{"https://spamoor.heze-devnet-2.ethpandaops.io", "spamoor", "heze-devnet-2", false},
		{"https://spamoor.heze-devnet-2.ethpandaops.io/", "spamoor", "heze-devnet-2", false},
		{"https://assertoor.glamsterdam-devnet-8.ethpandaops.io", "spamoor", "", true},
		{"https://spamoor.a.b.ethpandaops.io", "spamoor", "", true},
		{"https://spamoor.devnet.example.com", "spamoor", "", true},
		{"http://spamoor.devnet.ethpandaops.io", "spamoor", "", true},
		{"https://spamoor.devnet.ethpandaops.io/ui", "spamoor", "", true},
		{"https://spamoor.devnet.ethpandaops.io:8443", "spamoor", "", true},
		{"https://spamoor.ethpandaops.io", "spamoor", "", true},
	}

	for _, tt := range tests {
		got, err := devnetLabel(tt.url, tt.service, "ethpandaops.io")
		if tt.wantErr {
			assert.Error(t, err, tt.url)

			continue
		}

		require.NoError(t, err, tt.url)
		assert.Equal(t, tt.want, got, tt.url)
	}
}

func TestDevnetAPIPath(t *testing.T) {
	for _, ok := range []string{
		"/api/spammers", "/api/v1/test_run/4/status", "/api/spammer/1/",
		"/api/v1/rollouts", "/api/v1/public/hosts", "/api/v1/actions/resume", "/api/v1/actions/client-policy",
	} {
		_, err := devnetAPIPath(ok)
		assert.NoError(t, err, ok)
	}

	for _, bad := range []string{
		"/metrics", "api/spammers", "/api/../metrics", "/api//x", "/api/spammers?x=1",
		"/api/spammers/events", "/api/spammer/1/logs/stream", "/api/v1/events/stream", "/api/v1/test_run/1/events",
		"/api/v1/events", "/api/v1/public/events",
	} {
		_, err := devnetAPIPath(bad)
		assert.Error(t, err, bad)
	}
}

func TestDevnetRequestRelaysThroughOwningProxy(t *testing.T) {
	transport := &recordingTransport{body: `{"ok":true}`, contentType: "application/json"}
	svc := devnetTestService(t, transport, devnetTestSpamoor)

	rec := postDevnetOperation(svc, "devnet.request", `{
		"network": "focil-devnet-2", "service": "spamoor", "method": "post",
		"path": "/api/spammer/12/start", "query": {"force": true}, "body": {"name": "x"}
	}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"ok":true}`, rec.Body.String())
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))

	out := transport.last
	assert.Equal(t, http.MethodPost, out.Method)
	assert.Equal(t, "hosted.proxy", out.URL.Host)
	assert.Equal(t, "/devnet/spamoor/heze-devnet-2/api/spammer/12/start", out.URL.Path)
	assert.Equal(t, "force=true", out.URL.RawQuery)
	assert.Equal(t, "spamoor", out.Header.Get(handlers.DatasourceHeader))
	assert.Equal(t, "application/json", out.Header.Get("Content-Type"))
	assert.Equal(t, "Bearer hosted-token", out.Header.Get("Authorization"))
	assert.JSONEq(t, `{"name":"x"}`, string(transport.lastBody))
}

func TestDevnetRequestFailsFast(t *testing.T) {
	tests := []struct {
		name    string
		args    string
		relayed []types.DatasourceInfo
		status  int
		message string
	}{
		{"service not relayed", `{"network":"focil-devnet-2","service":"assertoor","path":"/api/v1/tests"}`,
			[]types.DatasourceInfo{devnetTestSpamoor}, http.StatusForbidden, "allowed_orgs"},
		{"unknown network", `{"network":"nope","service":"spamoor","path":"/api/spammers"}`,
			[]types.DatasourceInfo{devnetTestSpamoor}, http.StatusNotFound, "unknown network"},
		{"network without service", `{"network":"mainnet","service":"spamoor","path":"/api/spammers"}`,
			[]types.DatasourceInfo{devnetTestSpamoor}, http.StatusNotFound, "has no spamoor service"},
		{"unexpected host", `{"network":"odd-devnet","service":"spamoor","path":"/api/spammers"}`,
			[]types.DatasourceInfo{devnetTestSpamoor}, http.StatusBadGateway, "is not of the form"},
		{"bad method", `{"network":"focil-devnet-2","service":"spamoor","method":"TRACE","path":"/api/spammers"}`,
			[]types.DatasourceInfo{devnetTestSpamoor}, http.StatusBadRequest, "unsupported method"},
		{"streaming path", `{"network":"focil-devnet-2","service":"spamoor","path":"/api/spammers/events"}`,
			[]types.DatasourceInfo{devnetTestSpamoor}, http.StatusBadRequest, "not supported through the relay"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport := &recordingTransport{body: `{}`}
			rec := postDevnetOperation(devnetTestService(t, transport, tt.relayed...), "devnet.request", tt.args)

			assert.Equal(t, tt.status, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.message)
			assert.Nil(t, transport.last, "nothing is proxied")
		})
	}
}

func TestDevnetRequestErrorRemedies(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		header  http.Header
		message string
	}{
		{
			name: "anonymous write", status: http.StatusUnauthorized, body: "unauthorized",
			header: http.Header{
				handlers.DevnetIdentityHeader:       {"anonymous"},
				handlers.DevnetIdentityReasonHeader: {"the IdP refused the devnet token exchange (invalid_grant)"},
			},
			message: "requires a devnet identity for this endpoint (HTTP 401: unauthorized), and the request ran anonymously: " +
				"the IdP refused the devnet token exchange (invalid_grant)",
		},
		{
			name: "rejected token", status: http.StatusUnauthorized, body: "unauthorized",
			header:  http.Header{handlers.DevnetIdentityHeader: {"alice@example.com"}},
			message: "rejected the devnet token minted for alice@example.com",
		},
		{
			name: "allowed_orgs", status: http.StatusForbidden, body: "forbidden: insufficient org membership for this datasource\n",
			message: "not in the allowed_orgs for the spamoor relay",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport := &recordingTransport{status: tt.status, body: tt.body, header: tt.header}
			rec := postDevnetOperation(devnetTestService(t, transport, devnetTestSpamoor), "devnet.request",
				`{"network":"focil-devnet-2","service":"spamoor","method":"POST","path":"/api/spammer/1/pause"}`)

			assert.Equal(t, tt.status, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.message)
		})
	}
}

func TestDevnetRequestRelaysUpgradoorActions(t *testing.T) {
	transport := &recordingTransport{body: `{"ok":true}`, contentType: "application/json"}
	svc := devnetTestService(t, transport, devnetTestUpgradoor)

	rec := postDevnetOperation(svc, "devnet.request", `{
		"network": "devnet-2", "service": "upgradoor", "method": "POST",
		"path": "/api/v1/actions/resume", "body": {"rollout": "r-1", "reason": "roll the new image"}
	}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	out := transport.last
	assert.Equal(t, http.MethodPost, out.Method)
	assert.Equal(t, "/devnet/upgradoor/pq-devnet-2/api/v1/actions/resume", out.URL.Path)
	assert.Equal(t, "upgradoor", out.Header.Get(handlers.DatasourceHeader))
	assert.JSONEq(t, `{"rollout":"r-1","reason":"roll the new image"}`, string(transport.lastBody))
}

func TestDevnetListNetworksMarksRelayedServices(t *testing.T) {
	rec := postDevnetOperation(devnetTestService(t, &recordingTransport{}, devnetTestSpamoor), "devnet.list_networks", `{}`)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Data struct {
			Networks []listItem `json:"networks"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

	names := make([]string, 0, len(resp.Data.Networks))
	for _, n := range resp.Data.Networks {
		names = append(names, n.Name)
	}

	assert.Equal(t, []string{"devnet-2", "focil-devnet-2", "odd-devnet"}, names, "networks without a relayable service are omitted")

	services, _ := resp.Data.Networks[1].Extra["services"].(map[string]any)
	spamoor, _ := services["spamoor"].(map[string]any)
	assertoor, _ := services["assertoor"].(map[string]any)
	assert.Equal(t, true, spamoor["relayed"])
	assert.Equal(t, false, assertoor["relayed"])
	assert.Equal(t, "https://assertoor.heze-devnet-2.ethpandaops.io", assertoor["url"])
}

func TestGeneratedDevnetOperationsRelayTheSpecRequest(t *testing.T) {
	tests := []struct {
		operation, args, method, path, query, body string
	}{
		{
			operation: "upgradoor.get_host", args: `{"network": "devnet-2", "name": "node-1"}`,
			method: http.MethodGet, path: "/devnet/upgradoor/pq-devnet-2/api/v1/hosts/node-1",
		},
		{
			operation: "upgradoor.list_rollouts", args: `{"network": "devnet-2", "limit": 5.0}`,
			method: http.MethodGet, path: "/devnet/upgradoor/pq-devnet-2/api/v1/rollouts", query: "limit=5",
		},
		{
			operation: "upgradoor.roll",
			args:      `{"network": "devnet-2", "hosts": ["node-1", "node-2"], "staggered": true, "reason": "new image"}`,
			method:    http.MethodPost, path: "/devnet/upgradoor/pq-devnet-2/api/v1/actions/roll",
			body: `{"hosts": ["node-1", "node-2"], "staggered": true, "reason": "new image"}`,
		},
		{
			operation: "upgradoor.resume", args: `{"network": "devnet-2"}`,
			method: http.MethodPost, path: "/devnet/upgradoor/pq-devnet-2/api/v1/actions/resume", body: `{}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.operation, func(t *testing.T) {
			transport := &recordingTransport{body: `{}`, contentType: "application/json"}
			rec := postDevnetOperation(devnetTestService(t, transport, devnetTestUpgradoor), tt.operation, tt.args)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

			out := transport.last
			assert.Equal(t, tt.method, out.Method)
			assert.Equal(t, tt.path, out.URL.Path)
			assert.Equal(t, tt.query, out.URL.RawQuery)
			assert.Equal(t, "upgradoor", out.Header.Get(handlers.DatasourceHeader))

			if tt.body == "" {
				assert.Empty(t, transport.lastBody)
			} else {
				assert.JSONEq(t, tt.body, string(transport.lastBody))
			}
		})
	}
}

func TestGeneratedDevnetOperationsRejectBadArgumentsBeforeTheProxy(t *testing.T) {
	for args, message := range map[string]string{
		`{"name": "node-1"}`:                                "network is required",
		`{"network": "devnet-2"}`:                           `argument "name" is required`,
		`{"network": "devnet-2", "name": "../plan"}`:        "single path segment",
		`{"network": "devnet-2", "name": "node-1", "x": 1}`: `unknown argument "x"`,
	} {
		transport := &recordingTransport{}
		rec := postDevnetOperation(devnetTestService(t, transport, devnetTestUpgradoor), "upgradoor.get_host", args)

		var apiErr struct {
			Error string `json:"error"`
		}

		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &apiErr))
		assert.Equal(t, http.StatusBadRequest, rec.Code, args)
		assert.Contains(t, apiErr.Error, message, args)
		assert.Nil(t, transport.last, "nothing is proxied for %s", args)
	}
}

func TestGeneratedDevnetOperationsNeedTheServiceFeature(t *testing.T) {
	read, ok := catalogOperationByID("upgradoor.list_rollouts")
	require.True(t, ok)
	assert.False(t, read.Trigger)

	write, ok := catalogOperationByID("upgradoor.resume")
	require.True(t, ok)
	assert.True(t, write.Trigger, "writes run with the trigger tool")

	for _, op := range []catalogOperation{read, write} {
		assert.Equal(t, resourceFeature, op.resource)
		assert.Equal(t, "upgradoor", op.resourceName)
	}
}

var devnetTestToken = types.DatasourceInfo{
	Type: "devnet", Name: handlers.DevnetTokenRoute, Metadata: map[string]string{"domain_suffix": "ethpandaops.io"},
}

const devnetTestMinted = `{"token":"eyJ.minted.jwt","user":"alice@example.com","expires_at":"2099-01-01T00:00:00Z"}`

func devnetTokenTestService(t *testing.T, transport http.RoundTripper, relayed ...types.DatasourceInfo) *service {
	t.Helper()

	svc := devnetTestService(t, transport, relayed...)
	svc.cartographoorClient = tracoorOperationCartographoor{networks: map[string]discovery.Network{
		"focil-devnet-2": {Status: "active", ServiceURLs: &discovery.ServiceURLs{
			Spamoor:   "https://spamoor.heze-devnet-2.ethpandaops.io",
			Assertoor: "https://assertoor.heze-devnet-2.ethpandaops.io",
			Dora:      "https://dora.heze-devnet-2.ethpandaops.io",
		}},
		"devnet-2":   {Status: "active", ServiceURLs: &discovery.ServiceURLs{Upgradoor: "https://upgradoor.pq-devnet-2.ethpandaops.io"}},
		"old-devnet": {Status: "inactive", ServiceURLs: &discovery.ServiceURLs{Spamoor: "https://spamoor.old-devnet.ethpandaops.io"}},
		"odd-devnet": {Status: "active", ServiceURLs: &discovery.ServiceURLs{Spamoor: "https://spammer.odd.example.com"}},
		"split-devnet": {Status: "active", ServiceURLs: &discovery.ServiceURLs{
			Spamoor:   "https://spamoor.split-a.ethpandaops.io",
			Upgradoor: "https://upgradoor.split-b.ethpandaops.io",
		}},
		"mainnet": {Status: "active", ServiceURLs: &discovery.ServiceURLs{Forkmon: "https://forkmon.mainnet.ethpandaops.io"}},
	}}

	return svc
}

func TestDevnetTokenMintsThroughTheOwningProxy(t *testing.T) {
	for network, label := range map[string]string{"focil-devnet-2": "heze-devnet-2", "devnet-2": "pq-devnet-2"} {
		t.Run(network, func(t *testing.T) {
			transport := &recordingTransport{body: devnetTestMinted, contentType: "application/json"}
			rec := postDevnetOperation(devnetTokenTestService(t, transport, devnetTestToken), "devnet.token", `{"network":"`+network+`"}`)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
			assert.JSONEq(t, `{"kind":"object","data":{"network":"`+network+`","token":"eyJ.minted.jwt",`+
				`"user":"alice@example.com","expires_at":"2099-01-01T00:00:00Z"}}`, rec.Body.String())

			out := transport.last
			assert.Equal(t, http.MethodPost, out.Method)
			assert.Equal(t, "hosted.proxy", out.URL.Host)
			assert.Equal(t, "/devnet/token/"+label, out.URL.Path)
			assert.Empty(t, out.URL.RawQuery)
			assert.Equal(t, "Bearer hosted-token", out.Header.Get("Authorization"))
			assert.Empty(t, transport.lastBody)
		})
	}
}

func TestDevnetTokenFailsFast(t *testing.T) {
	tests := []struct {
		name, method, args string
		relayed            []types.DatasourceInfo
		status             int
		message            string
	}{
		{"not minted for the caller", http.MethodPost, `{"network":"focil-devnet-2"}`,
			[]types.DatasourceInfo{devnetTestSpamoor, devnetTestUpgradoor}, http.StatusForbidden, `Feature::\"devnet-token\"`},
		{"GET", http.MethodGet, `{"network":"focil-devnet-2"}`,
			[]types.DatasourceInfo{devnetTestToken}, http.StatusMethodNotAllowed, "takes POST"},
		{"no network", http.MethodPost, `{}`, []types.DatasourceInfo{devnetTestToken}, http.StatusBadRequest, "network is required"},
		{"unknown network", http.MethodPost, `{"network":"../evil"}`, []types.DatasourceInfo{devnetTestToken}, http.StatusNotFound, "no active devnet"},
		{"inactive network", http.MethodPost, `{"network":"old-devnet"}`, []types.DatasourceInfo{devnetTestToken}, http.StatusNotFound, "no active devnet"},
		{"network without devnet services", http.MethodPost, `{"network":"mainnet"}`,
			[]types.DatasourceInfo{devnetTestToken}, http.StatusNotFound, "lists no assertoor, spamoor, upgradoor URL"},
		{"unexpected host", http.MethodPost, `{"network":"odd-devnet"}`, []types.DatasourceInfo{devnetTestToken}, http.StatusNotFound, "is not of the form"},
		{"services under two names", http.MethodPost, `{"network":"split-devnet"}`,
			[]types.DatasourceInfo{devnetTestToken}, http.StatusNotFound, "two devnet names"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport := &recordingTransport{body: devnetTestMinted}
			svc := devnetTokenTestService(t, transport, tt.relayed...)

			req := httptest.NewRequest(tt.method, "/api/v1/operations/devnet.token", strings.NewReader(`{"args":`+tt.args+`}`))
			rec := httptest.NewRecorder()
			svc.handleDevnetOperation("devnet.token", rec, req)

			assert.Equal(t, tt.status, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.message)
			assert.Nil(t, transport.last, "nothing is proxied")
		})
	}
}

func TestDevnetTokenPassesOnTheProxysRefusal(t *testing.T) {
	tests := []struct {
		name, body string
		status     int
		want       int
		message    string
	}{
		{"devnet refuses", "auth.heze-devnet-2.ethpandaops.io issued no token for the caller (HTTP 403)\n", http.StatusForbidden,
			http.StatusForbidden, "issued no token for the caller"},
		{"policy denies", "forbidden: insufficient org membership for this datasource\n", http.StatusForbidden,
			http.StatusForbidden, `no authorization policy on the proxy grants you Feature::\"devnet-token\"`},
		{"authenticatoor down", "minting devnet token: authenticatoor returned HTTP 500\n", http.StatusBadGateway,
			http.StatusBadGateway, "returned HTTP 500"},
		{"answer without a token", `{"user":"alice@example.com"}`, http.StatusOK, http.StatusBadGateway, "without a token"},
		{"token with a line break", `{"token":"eyJ.a\nb","user":"alice@example.com"}`, http.StatusOK, http.StatusBadGateway, "without a token"},
		{"accepted", devnetTestMinted, http.StatusAccepted, http.StatusBadGateway, "HTTP 202 and no token"},
		{"expired token", `{"token":"eyJ.minted.jwt","user":"alice@example.com","expires_at":"2001-01-01T00:00:00Z"}`,
			http.StatusOK, http.StatusBadGateway, "without a token"},
		{"no content", ``, http.StatusNoContent, http.StatusBadGateway, `"error"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport := &recordingTransport{status: tt.status, body: tt.body}
			rec := postDevnetOperation(devnetTokenTestService(t, transport, devnetTestToken), "devnet.token", `{"network":"focil-devnet-2"}`)

			assert.Equal(t, tt.want, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.message)
			assert.NotContains(t, rec.Body.String(), "eyJ.minted.jwt")
			assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		})
	}
}

func TestDevnetTokenReportsAnUnreachableProxyAsSuch(t *testing.T) {
	transport := &recordingTransport{status: http.StatusServiceUnavailable, body: "upstream down"}
	svc := devnetTokenTestService(t, transport)
	svc.proxyService = proxy.NewRouter(svc.log, []proxy.ClientRoute{{Name: "hosted", Client: &routingProxyClient{url: "https://hosted.proxy"}}})

	rec := postDevnetOperation(svc, "devnet.token", `{"network":"focil-devnet-2"}`)
	assert.Equal(t, http.StatusBadGateway, rec.Code)
	assert.Contains(t, rec.Body.String(), "could not list your datasources")
	assert.Equal(t, "/datasources", transport.last.URL.Path, "nothing is minted")
}

// TestDevnetTokenIsNotAnAgentOperation pins that agents, local or hosted,
// cannot mint a raw devnet token: devnet.token is a CLI operation on the
// local server only, outside the catalog the search, query and trigger tools
// and the hosted operations route serve.
func TestDevnetTokenIsNotAnAgentOperation(t *testing.T) {
	_, inCatalog := catalogOperationByID("devnet.token")
	assert.False(t, inCatalog)

	transport := &recordingTransport{body: devnetTestMinted, contentType: "application/json"}
	svc := devnetTokenTestService(t, transport, devnetTestToken)
	args := map[string]any{"network": "focil-devnet-2"}

	everything := &hosted.Caller{Principal: "alice", GrantID: "grt_test", Permissions: hosted.Permissions{
		AllData: true, Workflows: []string{"deploy"}, Features: []string{"devnet-token", "upgradoor", "ethnode", "faucet", "uploads"},
	}}

	for name, caller := range map[string]agentCaller{"local": {}, "hosted": {conn: everything}} {
		for _, trigger := range []bool{false, true} {
			status, body, err := svc.callOperation(context.Background(), caller, "devnet.token", args, trigger)
			assert.Equal(t, http.StatusNotFound, status, name)
			require.Error(t, err, name)
			assert.Contains(t, err.Error(), "unknown operation", name)
			assert.Empty(t, body, name)
		}
	}

	svc.resourceRegistry = resource.NewRegistry(svc.log)
	c, _ := connectMCP(t, localMCPHandler(svc))

	text, isErr := callTool(t, c, "trigger", map[string]any{"operation": "devnet.token", "args": args})
	assert.True(t, isErr)
	assert.Contains(t, text, "unknown operation")
	assert.NotContains(t, searchOps(t, c, "devnet token"), "devnet.token")

	assert.Nil(t, transport.last, "no mint reached the proxy")
}
