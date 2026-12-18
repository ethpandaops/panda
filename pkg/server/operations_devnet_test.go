package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/operations"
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
	req := httptest.NewRequest(http.MethodPost, "/api/v2/operations/"+operation, strings.NewReader(`{"args":`+args+`}`))
	rec := httptest.NewRecorder()
	serveAsOperator(svc, operation, rec, req)

	return rec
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
	for _, suffix := range []string{":8443", "/api", ".other.example"} {
		transport := &recordingTransport{}
		svc := devnetTestService(t, transport, devnetTestSpamoor)
		svc.cartographoorClient = tracoorOperationCartographoor{networks: map[string]discovery.Network{
			"devnet": {ServiceURLs: &discovery.ServiceURLs{Spamoor: "https://spamoor.devnet.ethpandaops.io" + suffix}},
		}}
		rec := postDevnetOperation(svc, "devnet.request", `{"network":"devnet","service":"spamoor","path":"/api/spammers"}`)
		assert.Equal(t, http.StatusBadGateway, rec.Code, suffix)
		assert.Nil(t, transport.last, suffix)
	}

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
		{"inline query", `{"network":"focil-devnet-2","service":"spamoor","path":"/api/spammers?target=other"}`, []types.DatasourceInfo{devnetTestSpamoor}, http.StatusBadRequest, "canonical"},
		{"parent path", `{"network":"focil-devnet-2","service":"spamoor","path":"/api/../other"}`, []types.DatasourceInfo{devnetTestSpamoor}, http.StatusBadRequest, "canonical"},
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

func TestDevnetRequestPreservesAuthorizationStatus(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		header http.Header
	}{
		{
			name: "anonymous write", status: http.StatusUnauthorized, body: "unauthorized",
			header: http.Header{
				handlers.DevnetIdentityHeader:       {"anonymous"},
				handlers.DevnetIdentityReasonHeader: {"the IdP refused the devnet token exchange (invalid_grant)"},
			},
		},
		{
			name: "rejected token", status: http.StatusUnauthorized, body: "unauthorized",
			header: http.Header{handlers.DevnetIdentityHeader: {"alice@example.com"}},
		},
		{
			name: "allowed_orgs", status: http.StatusForbidden, body: "forbidden: insufficient org membership for this datasource\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport := &recordingTransport{status: tt.status, body: tt.body, header: tt.header}
			rec := postDevnetOperation(devnetTestService(t, transport, devnetTestSpamoor), "devnet.request",
				`{"network":"focil-devnet-2","service":"spamoor","method":"POST","path":"/api/spammer/1/pause"}`)

			assert.Equal(t, tt.status, rec.Code)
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
	assert.JSONEq(t, `{"networks":[
		{"name":"devnet-2","services":{"upgradoor":{"url":"https://upgradoor.pq-devnet-2.ethpandaops.io","relayed":false}}},
		{"name":"focil-devnet-2","services":{
			"spamoor":{"url":"https://spamoor.heze-devnet-2.ethpandaops.io","relayed":true},
			"assertoor":{"url":"https://assertoor.heze-devnet-2.ethpandaops.io","relayed":false}}},
		{"name":"odd-devnet","services":{"spamoor":{"url":"https://spammer.odd.example.com","relayed":true}}}
	]}`, rec.Body.String(), "networks without a devnet service are left out, and only relayed services are marked relayed")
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
			operation: "upgradoor.list_rollouts", args: `{"network": "devnet-2", "limit": 5}`,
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
			answers, err := recordedDevnetAnswers()
			require.NoError(t, err)

			answer := answers[tt.operation]
			transport := &recordingTransport{status: answer.status, body: answer.body, contentType: answer.contentType}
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
		`{"network": "devnet-2"}`:                           "name is required",
		`{"network": "devnet-2", "name": 7}`:                "name must be a string",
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
	assert.Equal(t, operations.Read, read.def.Effect)

	write, ok := catalogOperationByID("upgradoor.resume")
	require.True(t, ok)
	assert.Equal(t, operations.Trigger, write.def.Effect, "writes run with the trigger tool")

	for _, op := range []catalogOperation{read, write} {
		assert.Equal(t, operations.NeedsFeature("upgradoor"), op.def.Needs)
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
			renderRecorded(t, "devnet.token", rec)
			assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
			assert.JSONEq(t, `{"network":"`+network+`","token":"eyJ.minted.jwt",`+
				`"user":"alice@example.com","expires_at":"2099-01-01T00:00:00Z"}`, rec.Body.String())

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
	}{
		{"not minted for the caller", http.MethodPost, `{"network":"focil-devnet-2"}`,
			[]types.DatasourceInfo{devnetTestSpamoor, devnetTestUpgradoor}, http.StatusForbidden},
		{"GET", http.MethodGet, `{"network":"focil-devnet-2"}`,
			[]types.DatasourceInfo{devnetTestToken}, http.StatusMethodNotAllowed},
		{"no network", http.MethodPost, `{}`, []types.DatasourceInfo{devnetTestToken}, http.StatusBadRequest},
		{"unknown network", http.MethodPost, `{"network":"../evil"}`, []types.DatasourceInfo{devnetTestToken}, http.StatusNotFound},
		{"inactive network", http.MethodPost, `{"network":"old-devnet"}`, []types.DatasourceInfo{devnetTestToken}, http.StatusNotFound},
		{"network without devnet services", http.MethodPost, `{"network":"mainnet"}`,
			[]types.DatasourceInfo{devnetTestToken}, http.StatusNotFound},
		{"unexpected host", http.MethodPost, `{"network":"odd-devnet"}`, []types.DatasourceInfo{devnetTestToken}, http.StatusNotFound},
		{"services under two names", http.MethodPost, `{"network":"split-devnet"}`,
			[]types.DatasourceInfo{devnetTestToken}, http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport := &recordingTransport{body: devnetTestMinted}
			svc := devnetTokenTestService(t, transport, tt.relayed...)

			req := httptest.NewRequest(tt.method, "/api/v2/operations/devnet.token", strings.NewReader(`{"args":`+tt.args+`}`))
			rec := httptest.NewRecorder()
			serveAsOperator(svc, "devnet.token", rec, req)

			assert.Equal(t, tt.status, rec.Code)

			if tt.status == http.StatusMethodNotAllowed {
				assert.Equal(t, http.MethodPost, rec.Header().Get("Allow"))
			}
			assert.Nil(t, transport.last, "nothing is proxied")
		})
	}
}

func TestDevnetTokenPassesOnTheProxysRefusal(t *testing.T) {
	tests := []struct {
		name, body string
		status     int
		want       int
	}{
		{"devnet refuses", "auth.heze-devnet-2.ethpandaops.io issued no token for the caller (HTTP 403)\n", http.StatusForbidden,
			http.StatusForbidden},
		{"policy denies", "forbidden: insufficient org membership for this datasource\n", http.StatusForbidden,
			http.StatusForbidden},
		{"authenticatoor down", "minting devnet token: authenticatoor returned HTTP 500\n", http.StatusBadGateway,
			http.StatusBadGateway},
		{"answer without a token", `{"user":"alice@example.com"}`, http.StatusOK, http.StatusBadGateway},
		{"token with a line break", `{"token":"eyJ.a\nb","user":"alice@example.com"}`, http.StatusOK, http.StatusBadGateway},
		{"accepted", devnetTestMinted, http.StatusAccepted, http.StatusBadGateway},
		{"expired token", `{"token":"eyJ.minted.jwt","user":"alice@example.com","expires_at":"2001-01-01T00:00:00Z"}`,
			http.StatusOK, http.StatusBadGateway},
		{"no content", ``, http.StatusNoContent, http.StatusBadGateway},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport := &recordingTransport{status: tt.status, body: tt.body}
			rec := postDevnetOperation(devnetTokenTestService(t, transport, devnetTestToken), "devnet.token", `{"network":"focil-devnet-2"}`)

			assert.Equal(t, tt.want, rec.Code)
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
	assert.Equal(t, "/datasources", transport.last.URL.Path, "nothing is minted")
}

func TestDevnetTokenIsNotAnAgentOperation(t *testing.T) {
	_, inCatalog := catalogOperationByID("devnet.token")
	assert.False(t, inCatalog)

	transport := &recordingTransport{body: devnetTestMinted, contentType: "application/json"}
	svc := devnetTokenTestService(t, transport, devnetTestToken)
	args := map[string]any{"network": "focil-devnet-2"}

	everything := &grant.Connection{Principal: "alice", GrantID: "grt_test", Permissions: grant.Permissions{
		AllData: true, Workflows: []string{"deploy"}, Features: []string{"devnet-token", "upgradoor", "ethnode", "faucet", "uploads"},
	}}

	for name, caller := range map[string]*authority{"local": operatorAuthority(), "hosted": svc.connectionAuthority(everything)} {
		for _, trigger := range []bool{false, true} {
			media, err := svc.callOperation(withAuthority(context.Background(), caller), "devnet.token", args, trigger)
			require.Error(t, err, name)
			assert.Equal(t, http.StatusNotFound, resultStatus(media, err), name)
		}
	}

	svc.resourceRegistry = resource.NewRegistry(svc.log)
	c, _ := connectMCP(t, localMCPHandler(svc))

	_, isErr := callTool(t, c, "trigger", map[string]any{"operation": "devnet.token", "args": args})
	assert.True(t, isErr)
	assert.NotContains(t, searchOps(t, c, "devnet token"), "devnet.token")

	assert.Nil(t, transport.last, "no mint reached the proxy")
}

func TestDevnetListNetworksReadsTheRecordedCartographoorNetworks(t *testing.T) {
	data, err := os.ReadFile("testdata/contracts/cartographoor_devnet_networks.json")
	require.NoError(t, err)

	var recorded struct {
		Networks map[string]discovery.Network `json:"networks"`
	}
	require.NoError(t, json.Unmarshal(data, &recorded))

	svc := devnetTestService(t, &recordingTransport{}, devnetTestSpamoor, devnetTestUpgradoor)
	svc.cartographoorClient = tracoorOperationCartographoor{networks: recorded.Networks}

	rec := postDevnetOperation(svc, "devnet.list_networks", `{}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	renderRecorded(t, "devnet.list_networks", rec)

	var result operations.DevnetNetworks

	decoder := json.NewDecoder(rec.Body)
	decoder.DisallowUnknownFields()
	require.NoError(t, decoder.Decode(&result))

	service := func(name, network string, relayed bool) operations.DevnetService {
		return operations.DevnetService{URL: "https://" + name + "." + network + ".ethpandaops.io", Relayed: relayed}
	}

	assert.Equal(t, operations.DevnetNetworks{Networks: []operations.DevnetNetwork{
		{Name: "glamsterdam-devnet-8", Services: map[string]operations.DevnetService{
			"spamoor": service("spamoor", "glamsterdam-devnet-8", true), "assertoor": service("assertoor", "glamsterdam-devnet-8", false),
		}},
		{Name: "hegota-devnet-0", Services: map[string]operations.DevnetService{
			"spamoor":   service("spamoor", "hegota-devnet-0", true),
			"assertoor": service("assertoor", "hegota-devnet-0", false),
			"upgradoor": service("upgradoor", "hegota-devnet-0", true),
		}},
		{Name: "pilot-devnet-3", Services: map[string]operations.DevnetService{
			"spamoor":   service("spamoor", "pilot-devnet-3", true),
			"assertoor": service("assertoor", "pilot-devnet-3", false),
			"upgradoor": service("upgradoor", "pilot-devnet-3", true),
		}},
	}}, result, "mainnet and hoodi run no devnet service, so they are left out")
}

type devnetAnswer struct {
	status      int
	contentType string
	body        string
}

var recordedDevnetAnswers = sync.OnceValues(func() (map[string]devnetAnswer, error) {
	answers := map[string]devnetAnswer{}

	for _, op := range devnet.Operations() {
		data, err := os.ReadFile(filepath.Join("..", "..", "modules", "devnet", "testdata", "recorded", op.ID+".json"))
		if err != nil {
			return nil, err
		}

		var rec struct {
			Status      int             `json:"status"`
			ContentType string          `json:"content_type"`
			Body        json.RawMessage `json:"body"`
			Text        *string         `json:"text"`
		}

		if err := json.Unmarshal(data, &rec); err != nil {
			return nil, fmt.Errorf("%s: %w", op.ID, err)
		}

		answer := devnetAnswer{status: rec.Status, contentType: rec.ContentType, body: string(rec.Body)}
		if rec.Text != nil {
			answer.body = *rec.Text
		}

		answers[op.ID] = answer
	}

	return answers, nil
})

func recordedDevnetAnswer(method, relayPath string) (devnetAnswer, bool, error) {
	service, rest, _ := strings.Cut(strings.TrimPrefix(relayPath, "/devnet/"), "/")
	_, apiPath, _ := strings.Cut(rest, "/")
	segments := strings.Split("/"+apiPath, "/")

	answers, err := recordedDevnetAnswers()
	if err != nil {
		return devnetAnswer{}, false, err
	}

	best, fewest := "", len(segments)+1

	for _, op := range devnet.Operations() {
		template := strings.Split(op.Spec.Path, "/")
		if op.Service.Name != service || op.Spec.Method != method || len(template) != len(segments) {
			continue
		}

		params := 0

		for i, part := range template {
			switch {
			case strings.HasPrefix(part, "{"):
				params++
			case part != segments[i]:
				params = len(segments) + 1
			}
		}

		if params < fewest {
			best, fewest = op.ID, params
		}
	}

	answer, ok := answers[best]

	return answer, ok, nil
}
