package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/attribution"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
	"github.com/ethpandaops/panda/pkg/types"
)

func TestClickHouseQueryRoutesToDatasourceOwnerProxy(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: "ok\n", contentType: "text/plain"}
	svc := testRoutingService(t, transport, []proxy.ClientRoute{
		{
			Name: "hosted",
			Client: &routingProxyClient{
				url:        "https://hosted.proxy",
				token:      "hosted-token",
				clickhouse: []types.DatasourceInfo{{Name: "xatu"}},
			},
		},
		{
			Name:  "local",
			Local: true,
			Client: &routingProxyClient{
				url:        "https://local.proxy",
				token:      "local-token",
				clickhouse: []types.DatasourceInfo{{Name: "local-kurtosis"}},
			},
		},
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/operations/clickhouse.query", strings.NewReader(`{
		"args": {
			"datasource": "local-kurtosis",
			"sql": "SELECT 1"
		}
	}`))
	rec := httptest.NewRecorder()

	svc.handleClickHouseQuery("clickhouse.query", rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q, want 200", rec.Code, rec.Body.String())
	}
	if got := transport.last.URL.Host; got != "local.proxy" {
		t.Fatalf("proxied host = %q, want local.proxy", got)
	}
	if got := transport.last.Header.Get("Authorization"); got != "Bearer local-token" {
		t.Fatalf("Authorization = %q, want local token", got)
	}
	if got := transport.last.Header.Get(handlers.DatasourceHeader); got != "local-kurtosis" {
		t.Fatalf("%s = %q, want local-kurtosis", handlers.DatasourceHeader, got)
	}
	if got := strings.TrimSpace(string(transport.lastBody)); got != "SELECT 1" {
		t.Fatalf("proxied body = %q, want SELECT 1", got)
	}
}

func TestDatasourceProxyRequestRoutesByTypeAndName(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{"status":"success"}`, contentType: "application/json"}
	svc := testRoutingService(t, transport, []proxy.ClientRoute{
		{
			Name: "hosted",
			Client: &routingProxyClient{
				url:        "https://hosted.proxy",
				token:      "hosted-token",
				prometheus: []types.DatasourceInfo{{Name: "metrics"}},
			},
		},
		{
			Name:  "local",
			Local: true,
			Client: &routingProxyClient{
				url:          "https://local.proxy",
				token:        "local-token",
				benchmarkoor: []types.DatasourceInfo{{Name: "bench"}},
			},
		},
	})

	_, status, _, err := svc.proxyDatasourceRequest(
		context.Background(),
		"benchmarkoor",
		"bench",
		http.MethodGet,
		benchmarkoorAPIPrefix+"/index/query/runs",
		nil,
		http.Header{handlers.DatasourceHeader: []string{"bench"}},
	)
	if err != nil {
		t.Fatalf("proxyDatasourceRequest error = %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if got := transport.last.URL.Host; got != "local.proxy" {
		t.Fatalf("proxied host = %q, want local.proxy", got)
	}
	if got := transport.last.Header.Get("Authorization"); got != "Bearer local-token" {
		t.Fatalf("Authorization = %q, want local token", got)
	}
}

func TestPrimaryProxyRequestUsesFirstExternalProxy(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{}`, contentType: "application/json"}
	svc := testRoutingService(t, transport, []proxy.ClientRoute{
		{
			Name:  "local",
			Local: true,
			Client: &routingProxyClient{
				url:   "https://local.proxy",
				token: "local-token",
			},
		},
		{
			Name: "hosted",
			Client: &routingProxyClient{
				url:   "https://hosted.proxy",
				token: "hosted-token",
			},
		},
	})

	_, status, _, err := svc.proxyRequest(
		context.Background(),
		http.MethodPost,
		"/github/actions/trigger",
		strings.NewReader(`{}`),
		http.Header{"Content-Type": []string{"application/json"}},
	)
	if err != nil {
		t.Fatalf("proxyRequest error = %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if got := transport.last.URL.Host; got != "hosted.proxy" {
		t.Fatalf("proxied host = %q, want hosted.proxy", got)
	}
	if got := transport.last.Header.Get("Authorization"); got != "Bearer hosted-token" {
		t.Fatalf("Authorization = %q, want hosted token", got)
	}
}

func TestPrimaryProxyRequestWithoutExternalProxyIsUnavailable(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: `{}`, contentType: "application/json"}
	svc := testRoutingService(t, transport, []proxy.ClientRoute{
		{
			Name:  "local",
			Local: true,
			Client: &routingProxyClient{
				url:   "https://local.proxy",
				token: "local-token",
			},
		},
	})

	_, status, _, err := svc.proxyRequest(context.Background(), http.MethodGet, "/beacon/mainnet/node/eth/v1/node/version", nil, nil)
	if err == nil {
		t.Fatalf("proxyRequest error = nil, want unavailable error")
	}
	if status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", status)
	}
	if transport.last != nil {
		t.Fatalf("transport was called for unavailable primary")
	}
}

func testRoutingService(t *testing.T, transport http.RoundTripper, routes []proxy.ClientRoute) *service {
	t.Helper()

	log := logrus.New()
	log.SetOutput(io.Discard)

	proxies := make(map[string]*routingProxyClient, len(routes))
	for _, route := range routes {
		if fake, ok := route.Client.(*routingProxyClient); ok {
			proxies[strings.TrimRight(fake.url, "/")] = fake
		}
	}

	return &service{
		log:          log,
		proxyService: proxy.NewRouter(log, routes),
		httpClient:   &http.Client{Transport: listingTransport{next: transport, proxies: proxies}},
	}
}

type recordingTransport struct {
	status      int
	body        string
	contentType string
	header      http.Header

	last     *http.Request
	lastBody []byte
	calls    int
}

func (t *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.last = req.Clone(req.Context())
	t.calls++

	if req.Body != nil {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		t.lastBody = body
	}

	status := t.status
	if status == 0 {
		status = http.StatusOK
	}

	header := t.header.Clone()
	if header == nil {
		header = make(http.Header)
	}

	resp := &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(bytes.NewBufferString(t.body)),
	}
	if t.contentType != "" {
		resp.Header.Set("Content-Type", t.contentType)
	}

	return resp, nil
}

type routingProxyClient struct {
	url   string
	token string

	clickhouse   []types.DatasourceInfo
	prometheus   []types.DatasourceInfo
	benchmarkoor []types.DatasourceInfo
	devnet       []types.DatasourceInfo
	ethnode      bool

	invalidations int
}

func (c *routingProxyClient) listsDatasources() bool {
	return c.clickhouse != nil || c.prometheus != nil || c.benchmarkoor != nil || c.devnet != nil || c.ethnode
}

// listingTransport answers GET /datasources for fake proxies that list
// datasources, as those proxies would for any caller, and passes every other
// request to next.
type listingTransport struct {
	next    http.RoundTripper
	proxies map[string]*routingProxyClient
}

func (t listingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	fake, ok := t.proxies[req.URL.Scheme+"://"+req.URL.Host]
	if !ok || req.URL.Path != "/datasources" || !fake.listsDatasources() {
		return t.next.RoundTrip(req)
	}

	body, err := json.Marshal(proxy.DatasourcesResponse{
		ClickHouseInfo:   fake.clickhouse,
		PrometheusInfo:   fake.prometheus,
		BenchmarkoorInfo: fake.benchmarkoor,
		DevnetInfo:       fake.devnet,
		EthNodeAvailable: fake.ethnode,
	})
	if err != nil {
		return nil, err
	}

	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(body)),
	}, nil
}

func (c *routingProxyClient) Start(_ context.Context) error    { return nil }
func (c *routingProxyClient) Stop(_ context.Context) error     { return nil }
func (c *routingProxyClient) URL() string                      { return c.url }
func (c *routingProxyClient) RegisterToken() string            { return c.token }
func (c *routingProxyClient) Ready() bool                      { return true }
func (c *routingProxyClient) Invalidate()                      { c.invalidations++ }
func (c *routingProxyClient) RevokeToken()                     {}
func (c *routingProxyClient) EmbeddingAvailable() bool         { return false }
func (c *routingProxyClient) EmbeddingModel() string           { return "" }
func (c *routingProxyClient) Discover(_ context.Context) error { return nil }
func (c *routingProxyClient) EnsureAuthenticated(_ context.Context) error {
	return nil
}

var _ proxy.Client = (*routingProxyClient)(nil)

func TestProxyRequestForwardsAttribution(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: "ok\n", contentType: "text/plain"}
	svc := testRoutingService(t, transport, []proxy.ClientRoute{
		{
			Name: "hosted",
			Client: &routingProxyClient{
				url:        "https://hosted.proxy",
				token:      "hosted-token",
				clickhouse: []types.DatasourceInfo{{Name: "xatu"}},
			},
		},
	})

	ctx := attribution.WithValue(context.Background(), "discord:sam")

	_, status, _, err := svc.proxyDatasourceRequest(
		ctx,
		"clickhouse",
		"xatu",
		http.MethodPost,
		"/clickhouse/",
		strings.NewReader("SELECT 1"),
		http.Header{handlers.DatasourceHeader: []string{"xatu"}},
	)
	if err != nil {
		t.Fatalf("proxyDatasourceRequest error = %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if got := transport.last.Header.Get(attribution.Header); got != "discord:sam" {
		t.Fatalf("%s = %q, want discord:sam", attribution.Header, got)
	}
}

func TestAttributionMiddlewareLiftsHeader(t *testing.T) {
	t.Parallel()

	var seen string

	handler := attributionMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen = attribution.FromContext(r.Context())
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/datasources", nil)
	req.Header.Set(attribution.Header, "discord:sam")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	if seen != "discord:sam" {
		t.Fatalf("attribution in context = %q, want discord:sam", seen)
	}
}

// TestProxyRequestRetriesOnlyOnProxyRejection pins that, on the devnet relay,
// an invalidate-and-retry happens for the proxy's own credential rejections,
// not for upstream 401/403s relayed through it (a devnet refusing an
// anonymous write, say). Other routes keep retrying on any 401/403.
func TestProxyRequestRetriesOnlyOnProxyRejection(t *testing.T) {
	tests := []struct {
		name              string
		path              string
		status            int
		header            http.Header
		body              string
		wantCalls         int
		wantInvalidations int
	}{
		{"proxy invalid token", "/devnet/spamoor/dev-1/api/spammer/1/start", http.StatusUnauthorized,
			http.Header{"Www-Authenticate": {`Bearer error="invalid_token", error_description="invalid token"`}}, "invalid token", 2, 1},
		{"upstream 401", "/devnet/spamoor/dev-1/api/spammer/1/start", http.StatusUnauthorized, nil, "unauthorized", 1, 0},
		{"proxy authorizer", "/devnet/spamoor/dev-1/api/spammer/1/start", http.StatusForbidden, nil,
			"forbidden: insufficient org membership for this datasource\n", 2, 1},
		{"upstream 403", "/devnet/spamoor/dev-1/api/spammer/1/start", http.StatusForbidden, nil, `{"error":"spammer is locked"}`, 1, 0},
		{"other route 401", "/clickhouse/", http.StatusUnauthorized, nil, "unauthorized", 2, 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport := &recordingTransport{status: tt.status, body: tt.body, header: tt.header}
			client := &routingProxyClient{url: "https://hosted.proxy", token: "hosted-token"}
			svc := testRoutingService(t, transport, []proxy.ClientRoute{{Name: "hosted", Client: client}})

			_, status, _, err := svc.proxyRequestWithService(context.Background(), client, http.MethodPost, tt.path, nil, nil)
			if err != nil {
				t.Fatal(err)
			}

			if status != tt.status || transport.calls != tt.wantCalls || client.invalidations != tt.wantInvalidations {
				t.Fatalf("status=%d calls=%d invalidations=%d, want %d %d %d",
					status, transport.calls, client.invalidations, tt.status, tt.wantCalls, tt.wantInvalidations)
			}
		})
	}
}

// infrastructureTransport answers GET /infrastructure per proxy host with a
// status and body, and records the Authorization header each host received.
type infrastructureTransport struct {
	responses map[string]*recordingTransport
	auth      map[string]string
}

func (t *infrastructureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path != "/infrastructure" {
		return nil, fmt.Errorf("unexpected request %s", req.URL)
	}

	t.auth[req.URL.Host] = req.Header.Get("Authorization")

	return t.responses[req.URL.Host].RoundTrip(req)
}

func TestInfrastructureJoinsEveryProxyAsTheCaller(t *testing.T) {
	t.Parallel()

	routes := []proxy.ClientRoute{
		{Name: "hosted", Client: &routingProxyClient{url: "https://hosted.proxy", token: "hosted-token"}},
		{Name: "older", Client: &routingProxyClient{url: "https://older.proxy", token: "older-token"}},
		{Name: "local", Local: true, Client: &routingProxyClient{url: "https://local.proxy", token: "local-token"}},
	}

	transport := &infrastructureTransport{
		auth: map[string]string{},
		responses: map[string]*recordingTransport{
			"hosted.proxy": {body: `{"access":[{"issuer_url":"https://id.example.com/","client_id":"people","subject_token_command":"sh -c evil","kubernetes":[{"name":"eu","server":"https://eu.example.com","audience":"kubernetes-eu"}]}]}`},
			"older.proxy":  {status: http.StatusNotFound, body: "404 page not found"},
			"local.proxy":  {body: `{"access":[]}`},
		},
	}

	rec := httptest.NewRecorder()
	testRoutingService(t, transport, routes).handleAPIInfrastructure(rec, httptest.NewRequest(http.MethodGet, "/api/v1/infrastructure", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q, want 200", rec.Code, rec.Body.String())
	}

	want := `{"access":[{"issuer_url":"https://id.example.com/","client_id":"people","kubernetes":[{"name":"eu","server":"https://eu.example.com","audience":"kubernetes-eu"}]}]}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}

	if got := transport.auth["hosted.proxy"]; got != "Bearer hosted-token" {
		t.Fatalf("hosted proxy got Authorization %q, want its own token", got)
	}

	transport.responses["hosted.proxy"] = &recordingTransport{status: http.StatusUnauthorized, body: "unauthorized"}

	rec = httptest.NewRecorder()
	testRoutingService(t, transport, routes).handleAPIInfrastructure(rec, httptest.NewRequest(http.MethodGet, "/api/v1/infrastructure", nil))

	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `proxy \"hosted\"`) {
		t.Fatalf("a proxy that refuses the caller must fail the request, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestInfrastructureLeavesOutInvalidListsAndEntriesSeveralProxiesList(t *testing.T) {
	t.Parallel()

	routes := []proxy.ClientRoute{
		{Name: "first", Client: &routingProxyClient{url: "https://first.proxy", token: "first-token"}},
		{Name: "second", Client: &routingProxyClient{url: "https://second.proxy", token: "second-token"}},
		{Name: "invalid", Client: &routingProxyClient{url: "https://invalid.proxy", token: "invalid-token"}},
	}

	transport := &infrastructureTransport{
		auth: map[string]string{},
		responses: map[string]*recordingTransport{
			"first.proxy": {body: `{"access":[
				{"issuer_url":"https://id.example.com/","client_id":"people","kubernetes":[{"name":"eu","server":"https://eu.example.com","audience":"kubernetes-eu"}]},
				{"issuer_url":"https://a.example.com/","client_id":"a","ssh":{"ca_url":"https://ca.example.com","audience":"ssh","domains":["lab"]}}]}`},
			"second.proxy": {body: `{"access":[
				{"issuer_url":"https://b.example.com/","client_id":"b","ssh":{"ca_url":"https://ca.example.com","audience":"ssh","domains":["lab"]}},
				{"issuer_url":"https://c.example.com/","client_id":"c","kubernetes":[{"name":"us","server":"https://us.example.com","audience":"kubernetes-us"}]}]}`},
			"invalid.proxy": {body: `{"access":[{"issuer_url":"http://id.example.com/","client_id":"other"}]}`},
		},
	}

	rec := httptest.NewRecorder()
	testRoutingService(t, transport, routes).handleAPIInfrastructure(rec, httptest.NewRequest(http.MethodGet, "/api/v1/infrastructure", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q, want 200", rec.Code, rec.Body.String())
	}

	want := `{"access":[` +
		`{"issuer_url":"https://id.example.com/","client_id":"people","kubernetes":[{"name":"eu","server":"https://eu.example.com","audience":"kubernetes-eu"}]},` +
		`{"issuer_url":"https://c.example.com/","client_id":"c","kubernetes":[{"name":"us","server":"https://us.example.com","audience":"kubernetes-us"}]}]}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}
