package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/modules/clickhouse"
	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
	"github.com/ethpandaops/panda/pkg/resource"
	"github.com/ethpandaops/panda/pkg/types"
)

const personToken = "person-token"

type handlerTransport struct {
	handler http.Handler

	mu       sync.Mutex
	requests []*http.Request
}

func (t *handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.requests = append(t.requests, req.Clone(context.Background()))
	t.mu.Unlock()

	rec := httptest.NewRecorder()
	t.handler.ServeHTTP(rec, req)

	return rec.Result(), nil
}

func (t *handlerTransport) paths() []string {
	t.mu.Lock()
	defer t.mu.Unlock()

	paths := make([]string, 0, len(t.requests))
	for _, req := range t.requests {
		paths = append(paths, req.URL.Host+req.URL.Path)
	}

	return paths
}

func hostedTestService(t *testing.T, transport http.RoundTripper, routes []proxy.ClientRoute) *service {
	t.Helper()

	svc := testRoutingService(t, transport, routes)
	svc.delegationAudiences = make(map[string]string, len(routes))

	for _, route := range routes {
		if !route.Local {
			svc.delegationAudiences[route.Client.URL()] = route.Name
		}
	}

	return svc
}

func connectionContext(svc *service) context.Context {
	return withAuthority(context.Background(), testConnection(svc, grant.Permissions{AllData: true}, nil))
}

func showCreateTableResponse() []byte {
	data, _ := json.Marshal(map[string]any{
		"meta": []map[string]string{{"name": "statement"}},
		"data": []map[string]string{{"statement": "CREATE TABLE default.blocks\n(\n    `slot` UInt64\n)\nENGINE = MergeTree\nORDER BY slot"}},
		"rows": 1,
	})

	return data
}

func personProxy(t *testing.T, visible ...string) *handlerTransport {
	t.Helper()

	return &handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+personToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		switch r.URL.Path {
		case "/datasources":
			infos := make([]types.DatasourceInfo, 0, len(visible))
			for _, name := range visible {
				infos = append(infos, types.DatasourceInfo{Type: "clickhouse", Name: name})
			}

			_ = json.NewEncoder(w).Encode(map[string]any{"clickhouse_info": infos})
		case "/clickhouse/":
			if !slices.Contains(visible, r.Header.Get(handlers.DatasourceHeader)) {
				w.WriteHeader(http.StatusForbidden)
				return
			}

			_, _ = w.Write(showCreateTableResponse())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})}
}

func schemaTestService(t *testing.T, transport http.RoundTripper) *service {
	t.Helper()

	log := logrus.New()
	log.SetOutput(io.Discard)

	svc := hostedTestService(t, transport, []proxy.ClientRoute{{
		Name:   "hosted",
		Client: &routingProxyClient{url: "https://hosted.proxy", token: "server-token"},
	}})

	caller := module.Caller{Datasources: svc.callerDatasources, ClickHouseQuery: svc.callerClickHouseQuery}
	schema := clickhouse.New()
	schema.SetCaller(caller)

	reg := resource.NewRegistry(log)
	resource.RegisterDatasourcesResources(log, reg, caller.Datasources)

	if err := schema.RegisterResources(log, reg); err != nil {
		t.Fatalf("registering schema resources: %v", err)
	}

	svc.resourceRegistry = reg

	return svc
}

func readHostedResource(t *testing.T, svc *service, uri string) *httptest.ResponseRecorder {
	t.Helper()

	media, err := svc.resourcesRead(connectionContext(svc), operations.ResourcesReadArgs{URI: uri})

	rec := httptest.NewRecorder()
	writeOperationResult(rec, media, err)

	return rec
}

func TestHostedSchemaReadRefusesDatasourcesTheCallerCannotRead(t *testing.T) {
	t.Parallel()

	transport := personProxy(t, "xatu")
	svc := schemaTestService(t, transport)

	for _, uri := range []string{
		"clickhouse://tables/secret",
		"clickhouse://tables/secret/default",
		"clickhouse://tables/secret/default/blocks",
	} {
		rec := readHostedResource(t, svc, uri)
		if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "CREATE") {
			t.Fatalf("read %s status = %d, body = %q, want a refusal", uri, rec.Code, rec.Body.String())
		}
	}

	for _, path := range transport.paths() {
		if path != "hosted.proxy/datasources" {
			t.Fatalf("unexpected proxy request %s", path)
		}
	}
}

func TestHostedSchemaReadFetchesLiveSchemaAsTheCaller(t *testing.T) {
	t.Parallel()

	transport := personProxy(t, "xatu")
	svc := schemaTestService(t, transport)

	rec := readHostedResource(t, svc, "clickhouse://tables/xatu/default/blocks")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q, want 200", rec.Code, rec.Body.String())
	}

	if !strings.Contains(rec.Body.String(), `"slot"`) {
		t.Fatalf("body = %q, want the blocks schema", rec.Body.String())
	}

	paths := transport.paths()
	if len(paths) != 2 || paths[0] != "hosted.proxy/datasources" || paths[1] != "hosted.proxy/clickhouse/" {
		t.Fatalf("proxy requests = %v, want /datasources then /clickhouse/ as the person", paths)
	}
}

func TestHostedDatasourcesResourceListsOnlyTheCallersDatasources(t *testing.T) {
	t.Parallel()

	svc := schemaTestService(t, personProxy(t, "xatu"))

	rec := readHostedResource(t, svc, "datasources://clickhouse")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q, want 200", rec.Code, rec.Body.String())
	}

	var resp struct {
		Datasources []types.DatasourceInfo `json:"datasources"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding body %q: %v", rec.Body.String(), err)
	}

	if len(resp.Datasources) != 1 || resp.Datasources[0].Name != "xatu" {
		t.Fatalf("datasources = %+v, want only xatu", resp.Datasources)
	}
}

func TestHostedRequestsGoToTheProxyListingTheDatasource(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: "ok\n", contentType: "text/plain"}
	svc := hostedTestService(t, transport, []proxy.ClientRoute{
		{
			Name:   "hosted",
			Client: &routingProxyClient{url: "https://hosted.proxy", clickhouse: []types.DatasourceInfo{{Name: "xatu"}, {Name: "shared"}}},
		},
		{
			Name:   "other",
			Client: &routingProxyClient{url: "https://other.proxy", clickhouse: []types.DatasourceInfo{{Name: "elsewhere"}, {Name: "shared"}}},
		},
	})

	request := func(datasource string) (int, error) {
		_, status, _, err := svc.proxyDatasourceRequest(connectionContext(svc), "clickhouse", datasource,
			http.MethodPost, "/clickhouse/", strings.NewReader("SELECT 1"),
			http.Header{handlers.DatasourceHeader: []string{datasource}})

		return status, err
	}

	for _, datasource := range []string{"unlisted", "shared"} {
		if status, err := request(datasource); err == nil || status != http.StatusNotFound || transport.last != nil {
			t.Fatalf("%s: status = %d, err = %v, reached proxy = %v", datasource, status, err, transport.last != nil)
		}
	}

	for datasource, proxyName := range map[string]string{"xatu": "hosted", "elsewhere": "other"} {
		if status, err := request(datasource); err != nil || status != http.StatusOK {
			t.Fatalf("request to %s: status = %d, err = %v", datasource, status, err)
		}

		if want := proxyName + ".proxy"; transport.last.URL.Host != want {
			t.Fatalf("request to %s reached %s, want %s", datasource, transport.last.URL.Host, want)
		}

		if got := transport.last.Header.Get("Authorization"); got != "Bearer "+personToken {
			t.Fatalf("Authorization = %q, want the person's token", got)
		}

		if got, want := transport.last.Header.Get(proxy.DelegationHeader), "assertion-for-"+proxyName; got != want {
			t.Fatalf("%s = %q, want %q: each proxy gets an assertion for its own audience", proxy.DelegationHeader, got, want)
		}
	}
}

func TestHostedCredentialsOnlyGoToProxiesThatAcceptAgents(t *testing.T) {
	t.Parallel()

	transport := &handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"clickhouse_info": []types.DatasourceInfo{{Name: "xatu"}}})
	})}

	svc := hostedTestService(t, transport, []proxy.ClientRoute{
		{Name: "hosted", Client: &routingProxyClient{url: "https://hosted.proxy"}},
		{Name: "third-party", Client: &routingProxyClient{url: "https://third.proxy"}},
	})
	delete(svc.delegationAudiences, "https://third.proxy")

	datasources, err := svc.callerDatasources(connectionContext(svc))
	if err != nil || len(datasources) != 1 || datasources[0].ProxyName != "hosted" {
		t.Fatalf("datasources = %+v, err = %v, want only hosted's xatu", datasources, err)
	}

	_, status, _, err := svc.proxyRequestWithService(connectionContext(svc), svc.proxyRoutes()[1].Client, http.MethodGet, "/datasources", nil, nil)
	if err == nil || status != http.StatusForbidden {
		t.Fatalf("direct request to third-party proxy: status = %d, err = %v, want 403", status, err)
	}

	for _, path := range transport.paths() {
		if strings.HasPrefix(path, "third.proxy") {
			t.Fatalf("a request reached the proxy that does not accept agents: %s", path)
		}
	}
}

func TestProxyRequestDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()

	for _, delegated := range []bool{true, false} {
		transport := &handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/clickhouse/" {
				http.Redirect(w, r, "https://hosted.proxy/elsewhere", http.StatusTemporaryRedirect)
				return
			}

			_, _ = w.Write([]byte("followed"))
		})}

		routes := []proxy.ClientRoute{{
			Name:   "hosted",
			Client: &routingProxyClient{url: "https://hosted.proxy", token: "discovery-token", clickhouse: []types.DatasourceInfo{{Name: "xatu"}}},
		}}

		svc, ctx := testRoutingService(t, transport, routes), operatorContext()
		if delegated {
			svc = hostedTestService(t, transport, routes)
			ctx = connectionContext(svc)
		}

		data, _, _, err := svc.proxyDatasourceRequest(ctx, "clickhouse", "xatu",
			http.MethodPost, "/clickhouse/", strings.NewReader("SELECT 1"),
			http.Header{handlers.DatasourceHeader: []string{"xatu"}})
		if err == nil || !strings.Contains(err.Error(), "redirect") {
			t.Fatalf("delegated=%v: err = %v, data = %q, want a redirect error", delegated, err, data)
		}

		if paths := transport.paths(); len(paths) != 1 {
			t.Fatalf("delegated=%v: proxy requests = %v, want only the first", delegated, paths)
		}
	}
}

func TestHostedProxyResponseIsCapped(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: strings.Repeat("x", 1_000), contentType: "text/plain"}
	svc := hostedTestService(t, transport, []proxy.ClientRoute{{
		Name:   "hosted",
		Client: &routingProxyClient{url: "https://hosted.proxy", clickhouse: []types.DatasourceInfo{{Name: "xatu"}}},
	}})
	svc.cfg.Limits.ResponseBytes = 1_000

	query := func(limits grant.Limits) ([]byte, int, http.Header, error) {
		ctx := withAuthority(context.Background(), svc.connectionAuthority(&grant.Connection{
			Principal: "alice", GrantID: "grt_test", Permissions: grant.Permissions{AllData: true}, Limits: limits, ProxyHeaders: testProxyHeaders,
		}))

		return svc.proxyDatasourceRequest(ctx, "clickhouse", "xatu",
			http.MethodPost, "/clickhouse/", strings.NewReader("SELECT * FROM blocks"),
			http.Header{handlers.DatasourceHeader: []string{"xatu"}})
	}

	if data, status, _, err := query(grant.Limits{}); err != nil || status != http.StatusOK || len(data) != 1_000 {
		t.Fatalf("status = %d, err = %v, %d bytes, want a result of exactly the limit whole", status, err, len(data))
	}

	transport.body += "x"

	if data, status, _, err := query(grant.Limits{ResponseBytes: 1_001}); err != nil || status != http.StatusOK || len(data) != 1_001 {
		t.Fatalf("status = %d, err = %v, %d bytes, want the whole result for a person with a raised limit", status, err, len(data))
	}

	data, status, _, err := query(grant.Limits{})
	if status != http.StatusRequestEntityTooLarge || err == nil || !strings.Contains(err.Error(), "result too large") {
		t.Fatalf("status = %d, err = %v, want a result too large error", status, err)
	}

	if data != nil {
		t.Fatalf("returned %d bytes, want none", len(data))
	}
}

func TestHostedClickHouseQueryForwardsParametersOnlyAsQueryParameters(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: "x\n1\n", contentType: "text/tab-separated-values"}
	svc := hostedTestService(t, transport, []proxy.ClientRoute{{
		Name:   "hosted",
		Client: &routingProxyClient{url: "https://hosted.proxy", clickhouse: []types.DatasourceInfo{{Name: "xatu"}}},
	}})

	sql := "SELECT {x:UInt8} SETTINGS readonly = 0"
	body, _ := json.Marshal(map[string]any{"args": map[string]any{
		"datasource": "xatu",
		"sql":        sql,
		"parameters": map[string]any{"x": 1, "readonly": 0, "default_format": "JSON", "flag": true, "empty": nil, "items": []any{`a'b\c`, false, nil, []int{2, 3}}},
	}})

	rec := httptest.NewRecorder()
	svc.serveOperation(operations.ClickHouseQuery.ID, rec, httptest.NewRequest(http.MethodPost, "/api/v2/operations/clickhouse.query", bytes.NewReader(body)).WithContext(connectionContext(svc)))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rec.Code, rec.Body.String())
	}

	want := url.Values{
		"default_format": {"TabSeparatedWithNames"},
		"output_format_json_quote_64bit_integers": {"0"},
		"param_x":              {"1"},
		"param_readonly":       {"0"},
		"param_default_format": {"JSON"},
		"param_flag":           {"1"},
		"param_empty":          {`\N`},
		"param_items":          {`['a\'b\\c',0,NULL,[2,3]]`},
	}
	if got := transport.last.URL.Query(); got.Encode() != want.Encode() {
		t.Fatalf("query = %s, want %s", got.Encode(), want.Encode())
	}

	if string(transport.lastBody) != sql {
		t.Fatalf("body = %q, want the SQL unchanged", transport.lastBody)
	}
}

func TestHostedAgentRoutesLimitRequestBodies(t *testing.T) {
	t.Parallel()

	svc := hostedTestService(t, &recordingTransport{}, nil)

	r := hostedMCPHandler(svc)

	huge := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search","arguments":{"query":"` +
		strings.Repeat("a", publicRequestBodyLimit) + `"}}}`

	for _, target := range []string{"/mcp", "/api/v2/operations/network.list"} {
		req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(huge))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")

		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("POST %s status = %d, want 413", target, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v2/operations/network.list",
		io.MultiReader(strings.NewReader(`{"args":{"pad":"`), strings.NewReader(strings.Repeat("a", publicRequestBodyLimit)), strings.NewReader(`"}}`)))
	req.ContentLength = -1

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("chunked POST status = %d, want 413", rec.Code)
	}
}

type grantListingProxy struct{}

func (grantListingProxy) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := json.Marshal(proxy.DatasourcesResponse{
		ClickHouseInfo: []types.DatasourceInfo{{Type: "clickhouse", Name: req.Header.Get("X-Test-Lists")}},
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

func TestEachGrantSeesItsOwnDatasources(t *testing.T) {
	t.Parallel()

	svc := hostedTestService(t, grantListingProxy{}, []proxy.ClientRoute{{Name: "hosted", Client: &routingProxyClient{url: "https://hosted.proxy"}}})

	listAs := func(grantID string, perms grant.Permissions, datasource string) string {
		auth := testConnection(svc, perms, nil)
		auth.grantID = grantID
		auth.proxy.delegate = func(context.Context, string) (http.Header, error) {
			return http.Header{"Authorization": {"Bearer " + personToken}, "X-Test-Lists": {datasource}}, nil
		}

		req := httptest.NewRequest(http.MethodPost, "/api/v2/operations/datasources.list", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")

		rec := httptest.NewRecorder()
		publicTestHandler(svc, asTestConnection(auth)).ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("datasources.list as %s: status %d, body %s", grantID, rec.Code, rec.Body.String())
		}

		return rec.Body.String()
	}

	list := func(grantID, datasource string) string {
		return listAs(grantID, grant.Permissions{Datasources: []string{"clickhouse/" + datasource}}, datasource)
	}

	for _, tc := range []struct{ grant, datasource, other string }{
		{"grt_a", "xatu", "other"},
		{"grt_b", "other", "xatu"},
		{"grt_a", "other", "xatu"},
	} {
		body := list(tc.grant, tc.datasource)
		if !strings.Contains(body, `"`+tc.datasource+`"`) || strings.Contains(body, `"`+tc.other+`"`) {
			t.Errorf("%s granted %s sees %s", tc.grant, tc.datasource, body)
		}
	}

	everything := grant.Permissions{AllData: true}
	if body := listAs("grt_c", everything, "xatu"); !strings.Contains(body, `"xatu"`) {
		t.Errorf("grt_c sees %s", body)
	}

	if body := listAs("grt_d", everything, "other"); !strings.Contains(body, `"other"`) || strings.Contains(body, `"xatu"`) {
		t.Errorf("grt_d, with the same permissions as grt_c, sees %s", body)
	}
}
