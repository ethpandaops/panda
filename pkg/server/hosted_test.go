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
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/modules/clickhouse"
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
	svc.delegatedHeaders = func(context.Context) (http.Header, error) {
		return http.Header{
			"Authorization":        []string{"Bearer " + personToken},
			proxy.DelegationHeader: []string{"assertion"},
		}, nil
	}

	return svc
}

type discoveryProxy struct {
	routingProxyClient
	queries atomic.Int32
}

func (d *discoveryProxy) ClickHouseQuery(_ context.Context, _, _ string, _ url.Values) ([]byte, error) {
	d.queries.Add(1)

	return showCreateTableResponse(), nil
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

func schemaTestService(t *testing.T, transport http.RoundTripper, schema clickhouse.SchemaClient) *service {
	t.Helper()

	log := logrus.New()
	log.SetOutput(io.Discard)

	svc := hostedTestService(t, transport, []proxy.ClientRoute{{
		Name: "hosted",
		Client: &routingProxyClient{
			url:        "https://hosted.proxy",
			token:      "discovery-token",
			clickhouse: []types.DatasourceInfo{{Name: "xatu"}, {Name: "secret"}},
		},
	}})

	reg := resource.NewRegistry(log)
	clickhouse.RegisterSchemaResources(log, reg, schema)
	svc.resourceRegistry = reg

	return svc
}

func readHostedResource(t *testing.T, svc *service, uri string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/", nil)

	rec, err := runResourceRead(svc, req, map[string]any{"uri": uri})
	if err != nil {
		t.Fatalf("runResourceRead(%q) error = %v", uri, err)
	}

	return rec
}

func TestHostedSchemaReadRefusesDatasourcesTheCallerCannotRead(t *testing.T) {
	t.Parallel()

	log := logrus.New()
	log.SetOutput(io.Discard)

	discovery := &discoveryProxy{}
	schema := clickhouse.NewSchemaClient(log, clickhouse.SchemaConfig{}, discovery)
	schema.UpdateDatasources([]clickhouse.SchemaDiscoveryDatasource{
		{Name: "xatu", Cluster: "xatu"},
		{Name: "secret", Cluster: "secret"},
	})

	transport := personProxy(t, "xatu")
	svc := schemaTestService(t, transport, schema)

	for _, uri := range []string{
		"clickhouse://tables/secret",
		"clickhouse://tables/secret/default",
		"clickhouse://tables/secret/default/blocks",
	} {
		rec := readHostedResource(t, svc, uri)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("read %s status = %d, body = %q, want 404", uri, rec.Code, rec.Body.String())
		}
	}

	if got := discovery.queries.Load(); got != 0 {
		t.Fatalf("discovery account ran %d schema queries, want 0", got)
	}

	for _, path := range transport.paths() {
		if path != "hosted.proxy/datasources" {
			t.Fatalf("unexpected proxy request %s", path)
		}
	}
}

func TestHostedSchemaReadFetchesLiveSchemaAsTheCaller(t *testing.T) {
	t.Parallel()

	log := logrus.New()
	log.SetOutput(io.Discard)

	discovery := &discoveryProxy{}
	schema := clickhouse.NewSchemaClient(log, clickhouse.SchemaConfig{}, discovery)
	schema.UpdateDatasources([]clickhouse.SchemaDiscoveryDatasource{{Name: "xatu", Cluster: "xatu"}})

	transport := personProxy(t, "xatu")
	svc := schemaTestService(t, transport, schema)

	rec := readHostedResource(t, svc, "clickhouse://tables/xatu/default/blocks")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q, want 200", rec.Code, rec.Body.String())
	}

	if !strings.Contains(rec.Body.String(), `"slot"`) {
		t.Fatalf("body = %q, want the blocks schema", rec.Body.String())
	}

	if got := discovery.queries.Load(); got != 0 {
		t.Fatalf("discovery account ran %d schema queries, want 0", got)
	}

	paths := transport.paths()
	if len(paths) != 2 || paths[1] != "hosted.proxy/clickhouse/" {
		t.Fatalf("proxy requests = %v, want /datasources then /clickhouse/ as the person", paths)
	}
}

type cachedSchema struct {
	clusters map[string]*clickhouse.ClusterTables
}

func (c *cachedSchema) Start(context.Context) error                              { return nil }
func (c *cachedSchema) Stop() error                                              { return nil }
func (c *cachedSchema) UpdateDatasources([]clickhouse.SchemaDiscoveryDatasource) {}
func (c *cachedSchema) GetAllTables() map[string]*clickhouse.ClusterTables       { return c.clusters }
func (c *cachedSchema) GetClusterTables(name string) (*clickhouse.ClusterTables, bool) {
	cluster, ok := c.clusters[name]

	return cluster, ok
}

func (c *cachedSchema) GetTableInCluster(cluster, database, table string) (*clickhouse.TableSchema, bool) {
	tables, ok := c.clusters[cluster]
	if !ok {
		return nil, false
	}

	schema, ok := tables.Tables[database+"."+table]

	return schema, ok
}

func (c *cachedSchema) FetchTablesInCluster(_ context.Context, name, _ string) (*clickhouse.ClusterTables, error) {
	if _, ok := c.clusters[name]; !ok {
		return nil, clickhouse.ErrSchemaClusterNotConfigured
	}

	return &clickhouse.ClusterTables{ClusterName: name, Tables: map[string]*clickhouse.TableSchema{
		"default.live_table": {Database: "default", Name: "live_table"},
	}}, nil
}

func (c *cachedSchema) FetchTableInCluster(context.Context, string, string, string) (*clickhouse.TableSchema, error) {
	return nil, clickhouse.ErrSchemaClusterNotConfigured
}

func TestHostedSchemaReadIgnoresTheDiscoveryCache(t *testing.T) {
	t.Parallel()

	cluster := func(name string) *clickhouse.ClusterTables {
		return &clickhouse.ClusterTables{
			ClusterName: name,
			Tables: map[string]*clickhouse.TableSchema{
				"default." + name + "_table": {Database: "default", Name: name + "_table"},
				"internal.discovery_only":    {Database: "internal", Name: "discovery_only"},
			},
		}
	}

	schema := &cachedSchema{clusters: map[string]*clickhouse.ClusterTables{
		"xatu":   cluster("xatu"),
		"secret": cluster("secret"),
	}}

	svc := schemaTestService(t, personProxy(t, "xatu", "fresh"), schema)

	for _, uri := range []string{"clickhouse://tables/xatu", "clickhouse://tables/xatu?include=tables", "clickhouse://tables/xatu/default"} {
		rec := readHostedResource(t, svc, uri)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "xatu_table") || strings.Contains(rec.Body.String(), "internal") {
			t.Fatalf("%s: status = %d, body = %q, want only the live listing", uri, rec.Code, rec.Body.String())
		}

		if strings.Contains(uri, "tables") && uri != "clickhouse://tables/xatu" && !strings.Contains(rec.Body.String(), "live_table") {
			t.Fatalf("%s: body = %q, want the live table", uri, rec.Body.String())
		}
	}

	rec := readHostedResource(t, svc, "clickhouse://tables/xatu/internal/discovery_only")
	if rec.Code < 400 || strings.Contains(rec.Body.String(), "discovery_only\"") {
		t.Fatalf("table only in the cache: status = %d, body = %q, want an error", rec.Code, rec.Body.String())
	}

	rec = readHostedResource(t, svc, "clickhouse://tables/secret/default")
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "secret_table") {
		t.Fatalf("unreadable datasource: status = %d, body = %q, want 404 without its tables", rec.Code, rec.Body.String())
	}

	rec = readHostedResource(t, svc, "clickhouse://tables/fresh")
	if rec.Code < 400 || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("uncached datasource: status = %d, body = %q, want an error naming no other datasource", rec.Code, rec.Body.String())
	}
}

func TestHostedDatasourcesResourceListsOnlyTheCallersDatasources(t *testing.T) {
	t.Parallel()

	svc := schemaTestService(t, personProxy(t, "xatu"), &cachedSchema{})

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

func TestHostedProxyRequestOnlyGoesToTheDelegatedProxy(t *testing.T) {
	t.Parallel()

	transport := &recordingTransport{body: "ok\n", contentType: "text/plain"}
	svc := hostedTestService(t, transport, []proxy.ClientRoute{
		{
			Name: "hosted",
			Client: &routingProxyClient{
				url:        "https://hosted.proxy",
				token:      "discovery-token",
				clickhouse: []types.DatasourceInfo{{Name: "xatu"}},
			},
		},
		{
			Name:  "local",
			Local: true,
			Client: &routingProxyClient{
				url:        "http://127.0.0.1:9999",
				clickhouse: []types.DatasourceInfo{{Name: "local-kurtosis"}},
			},
		},
		{
			Name: "other",
			Client: &routingProxyClient{
				url:        "https://other.proxy",
				token:      "other-token",
				clickhouse: []types.DatasourceInfo{{Name: "elsewhere"}},
			},
		},
	})

	for _, datasource := range []string{"local-kurtosis", "elsewhere"} {
		_, _, _, err := svc.proxyDatasourceRequest(context.Background(), "clickhouse", datasource,
			http.MethodPost, "/clickhouse/", strings.NewReader("SELECT 1"),
			http.Header{handlers.DatasourceHeader: []string{datasource}})
		if err == nil {
			t.Fatalf("request to %s succeeded, want an error", datasource)
		}

		if transport.last != nil {
			t.Fatalf("request to %s reached %s", datasource, transport.last.URL.Host)
		}
	}

	_, status, _, err := svc.proxyDatasourceRequest(context.Background(), "clickhouse", "xatu",
		http.MethodPost, "/clickhouse/", strings.NewReader("SELECT 1"),
		http.Header{handlers.DatasourceHeader: []string{"xatu"}})
	if err != nil || status != http.StatusOK {
		t.Fatalf("request to xatu: status = %d, err = %v", status, err)
	}

	if got := transport.last.Header.Get("Authorization"); got != "Bearer "+personToken {
		t.Fatalf("Authorization = %q, want the person's token", got)
	}

	if got := transport.last.Header.Get(proxy.DelegationHeader); got != "assertion" {
		t.Fatalf("%s = %q, want the assertion", proxy.DelegationHeader, got)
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

		svc := testRoutingService(t, transport, routes)
		if delegated {
			svc = hostedTestService(t, transport, routes)
		}

		data, _, _, err := svc.proxyDatasourceRequest(context.Background(), "clickhouse", "xatu",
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

	transport := &recordingTransport{body: strings.Repeat("x", hostedProxyResponseLimit+1), contentType: "text/plain"}
	svc := hostedTestService(t, transport, []proxy.ClientRoute{{
		Name:   "hosted",
		Client: &routingProxyClient{url: "https://hosted.proxy", clickhouse: []types.DatasourceInfo{{Name: "xatu"}}},
	}})

	data, _, _, err := svc.proxyDatasourceRequest(context.Background(), "clickhouse", "xatu",
		http.MethodPost, "/clickhouse/", strings.NewReader("SELECT * FROM blocks"),
		http.Header{handlers.DatasourceHeader: []string{"xatu"}})
	if err == nil || !strings.Contains(err.Error(), "result too large") {
		t.Fatalf("err = %v, want a result too large error", err)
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
		"parameters": map[string]any{"x": 1, "readonly": 0, "default_format": "JSON"},
	}})

	rec := httptest.NewRecorder()
	svc.handleClickHouseQuery(rec, httptest.NewRequest(http.MethodPost, "/api/v1/operations/clickhouse.query", bytes.NewReader(body)))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rec.Code, rec.Body.String())
	}

	want := url.Values{
		"default_format":       {"TabSeparatedWithNames"},
		"param_x":              {"1"},
		"param_readonly":       {"0"},
		"param_default_format": {"JSON"},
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

	r := chi.NewRouter()
	svc.mountHostedAgentRoutes(r, func(next http.Handler) http.Handler { return next })

	huge := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search","arguments":{"query":"` +
		strings.Repeat("a", hostedRequestBodyLimit) + `"}}}`

	for _, target := range []string{"/mcp", "/api/v1/operations/network.list"} {
		req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(huge))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")

		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("POST %s status = %d, want 413", target, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/operations/network.list",
		io.MultiReader(strings.NewReader(`{"args":{"pad":"`), strings.NewReader(strings.Repeat("a", hostedRequestBodyLimit)), strings.NewReader(`"}}`)))
	req.ContentLength = -1

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("chunked POST status = %d, want 413", rec.Code)
	}
}
