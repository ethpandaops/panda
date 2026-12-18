package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
	"github.com/ethpandaops/panda/pkg/resource"
	"github.com/ethpandaops/panda/pkg/types"
)

const refusedByTest = http.StatusTeapot

func refuseWithoutHeader(header string, then func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		accepted := then(next)

		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get(header) == "" {
				w.WriteHeader(refusedByTest)

				return
			}

			accepted.ServeHTTP(w, r)
		})
	}
}

func routeTarget(pattern string) string {
	return strings.NewReplacer("{operationID}", "network.list", "{id}", "missing", "{token}", "missing", "*", "x").Replace(pattern)
}

func routeMethod(rt route) string {
	if rt.method == anyMethod {
		return http.MethodPost
	}

	return rt.method
}

func walkedRoutes(t *testing.T, h http.Handler) []string {
	t.Helper()

	return parityRouteList(t, h)
}

func expectedRoutes(routes []route) []string {
	var listed []string

	for _, rt := range routes {
		if rt.method != anyMethod {
			listed = append(listed, rt.method+" "+rt.pattern)

			continue
		}

		for _, method := range []string{"CONNECT", "DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT", "QUERY", "TRACE"} {
			listed = append(listed, method+" "+rt.pattern)
		}
	}

	slices.Sort(listed)

	return listed
}

func servedBy(routes []route, auth listenerAuth) []route {
	return slices.DeleteFunc(slices.Clone(routes), func(rt route) bool { return !auth.accepts(rt) })
}

func (s *service) trustedRoutes() []route {
	return servedBy(s.routes(), s.trustedCredentials())
}

func (s *service) publicRoutes() []route {
	return servedBy(s.routes(), s.publicCredentials(testIdentity{agent: passThrough, person: passThrough}))
}

func TestTheRouteMatrixListsEveryRouteEachListenerServes(t *testing.T) {
	t.Parallel()

	svc := parityService(t, &parityUpstream{}, true)
	trusted := trustedRouter(svc)
	public := publicTestHandler(svc, passThrough)

	if got, want := walkedRoutes(t, trusted), expectedRoutes(svc.trustedRoutes()); !slices.Equal(got, want) {
		t.Fatalf("trusted listener serves %v\nthe matrix lists %v", got, want)
	}

	if got, want := walkedRoutes(t, public), expectedRoutes(svc.publicRoutes()); !slices.Equal(got, want) {
		t.Fatalf("public listener serves %v\nthe matrix lists %v", got, want)
	}

	sameRoute := func(a route) func(route) bool {
		return func(b route) bool {
			return a.method == b.method && a.pattern == b.pattern && a.credential == b.credential
		}
	}

	for _, rt := range svc.routes() {
		if !slices.ContainsFunc(svc.trustedRoutes(), sameRoute(rt)) && !slices.ContainsFunc(svc.publicRoutes(), sameRoute(rt)) {
			t.Errorf("no listener serves %s %s, which takes a %s credential", rt.method, rt.pattern, rt.credential)
		}
	}

	for listener, routes := range map[string][]route{"trusted": svc.trustedRoutes(), "public": svc.publicRoutes()} {
		for i, a := range routes {
			for _, b := range routes[i+1:] {
				if a.pattern == b.pattern && (a.method == b.method || a.method == anyMethod || b.method == anyMethod) {
					t.Errorf("the %s listener has two routes for %s %s", listener, b.method, b.pattern)
				}
			}
		}
	}

	for _, rt := range svc.trustedRoutes() {
		if rt.credential != credOperator && rt.credential != credAnyone && rt.credential != credUploadLink {
			t.Errorf("trusted route %s %s takes a %s credential", rt.method, rt.pattern, rt.credential)
		}
	}

	var shared []string

	for _, rt := range svc.publicRoutes() {
		if rt.credential == credOperator {
			t.Errorf("public route %s %s trusts the operator", rt.method, rt.pattern)
		}

		if slices.ContainsFunc(svc.trustedRoutes(), func(trusted route) bool { return trusted.pattern == rt.pattern }) && !slices.Contains(shared, rt.pattern) {
			shared = append(shared, rt.pattern)
		}
	}

	slices.Sort(shared)

	want := []string{"/api/v1/operations/{operationID}", "/api/v1/uploads/publish", "/api/v2/catalog", "/api/v2/operations/{operationID}", "/health", "/mcp", "/ready", "/skills/*", "/u/{id}", "/u/{id}/raw", "/upload/{token}"}
	if !slices.Equal(shared, want) {
		t.Fatalf("paths on both listeners = %v, want %v", shared, want)
	}
}

func TestListenersServeOnlyRoutesWhoseCredentialTheyAccept(t *testing.T) {
	t.Parallel()

	svc := parityService(t, &parityUpstream{}, true)
	public := svc.publicCredentials(testIdentity{agent: passThrough, person: passThrough})

	for listener, accepts := range map[string]listenerAuth{"trusted": svc.trustedCredentials(), "public": public} {
		for _, cred := range []credential{credAnyone, credOperator, credConnection, credSession, credUploadLink} {
			r := chi.NewRouter()
			mountRoutes(r, []route{{http.MethodGet, "/x", cred, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })}}, accepts)

			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))

			wantRefused := (listener == "trusted" && (cred == credConnection || cred == credSession)) ||
				(listener == "public" && cred == credOperator)
			if (rec.Code == http.StatusNotFound) != wantRefused {
				t.Errorf("%s listener with a %s route answered %d, want refused %v", listener, cred, rec.Code, wantRefused)
			}
		}
	}
}

func TestTheTrustedListenerGuardsEveryRoute(t *testing.T) {
	t.Parallel()

	svc := parityService(t, &parityUpstream{}, false)
	svc.buildMCP()

	refuseAll := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(refusedByTest) })
	}

	guarded := trustedRouter(svc, refuseAll)

	for _, rt := range svc.trustedRoutes() {
		rec := httptest.NewRecorder()
		guarded.ServeHTTP(rec, httptest.NewRequest(routeMethod(rt), routeTarget(rt.pattern), strings.NewReader(`{}`)))

		if rec.Code != refusedByTest {
			t.Errorf("%s %s answered %d without passing the listener's guard", rt.method, rt.pattern, rec.Code)
		}
	}
}

func TestPublicRoutesRefuseCallersWithoutTheirCredential(t *testing.T) {
	t.Parallel()

	upstream := &parityUpstream{}
	svc := parityService(t, upstream, true)

	everything := grant.Permissions{AllData: true, Features: []string{proxy.FeatureEthNode}}
	agent := refuseWithoutHeader("X-Test-Agent", asTestConnection(testConnection(svc, everything, nil)))
	person := refuseWithoutHeader("X-Test-Person", passThrough)

	public := publicTestHandlerFor(svc, testIdentity{agent: agent, person: person})

	header := map[credential]string{credConnection: "X-Test-Agent", credSession: "X-Test-Person"}

	for _, rt := range svc.publicRoutes() {
		send := func(credentialHeader string) int {
			req := httptest.NewRequest(routeMethod(rt), routeTarget(rt.pattern), strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")

			if credentialHeader != "" {
				req.Header.Set(credentialHeader, "yes")
			}

			rec := httptest.NewRecorder()
			public.ServeHTTP(rec, req)

			return rec.Code
		}

		switch name, needs := header[rt.credential]; {
		case needs && send("") != refusedByTest:
			t.Errorf("%s %s answered a caller without a %s credential", rt.method, rt.pattern, rt.credential)
		case needs && send(name) == refusedByTest:
			t.Errorf("%s %s refused a caller with a %s credential", rt.method, rt.pattern, rt.credential)
		case !needs && send("") == refusedByTest:
			t.Errorf("%s %s asked for a credential it does not need", rt.method, rt.pattern)
		}
	}

	for _, rt := range svc.trustedRoutes() {
		if rt.credential != credOperator || slices.ContainsFunc(svc.publicRoutes(), func(p route) bool { return p.pattern == rt.pattern }) {
			continue
		}

		req := httptest.NewRequest(routeMethod(rt), routeTarget(rt.pattern), strings.NewReader(`{}`))
		req.Header.Set("X-Test-Agent", "yes")
		req.Header.Set("X-Test-Person", "yes")

		rec := httptest.NewRecorder()
		public.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("the public listener answered the operator route %s %s with %d", rt.method, rt.pattern, rec.Code)
		}
	}

	if calls := upstream.take(); len(calls) > 0 {
		t.Fatalf("refused requests reached upstream: %v", calls)
	}
}

func TestEveryListenerServesMCPResourcesWithinItsCallersGrant(t *testing.T) {
	t.Parallel()

	upstream := &parityUpstream{}
	svc := parityService(t, upstream, true)
	resource.RegisterDatasourcesResources(svc.log, svc.resourceRegistry, svc.callerDatasources)
	svc.resourceRegistry.RegisterTemplate(types.TemplateResource{
		Template: mcp.NewResourceTemplate("clickhouse://tables/{cluster}", "ClickHouse Cluster Databases"),
		Pattern:  regexp.MustCompile(`^clickhouse://tables/([^/]+)$`),
		Handler:  func(context.Context, string) (string, error) { return `{"databases":["default"]}`, nil },
	})

	everything, nothing := &usageCapture{}, &usageCapture{}
	local, _ := connectMCP(t, localMCPHandler(svc))
	allData, _ := connectMCP(t, publicTestHandler(svc, asTestConnection(testConnection(svc, grant.Permissions{AllData: true}, everything.record))))
	noData, _ := connectMCP(t, publicTestHandler(svc, asTestConnection(testConnection(svc, grant.Permissions{}, nothing.record))))

	ctx := context.Background()
	read := func(uri string) mcp.ReadResourceRequest {
		return mcp.ReadResourceRequest{Params: mcp.ReadResourceParams{URI: uri}}
	}

	listed := func(c *client.Client) (resources, templates []string) {
		t.Helper()

		res, err := c.ListResources(ctx, mcp.ListResourcesRequest{})
		require.NoError(t, err)

		for _, r := range res.Resources {
			if !strings.HasPrefix(r.URI, skillScheme) {
				resources = append(resources, r.URI)
			}
		}

		tmpl, err := c.ListResourceTemplates(ctx, mcp.ListResourceTemplatesRequest{})
		require.NoError(t, err)

		for _, t := range tmpl.ResourceTemplates {
			templates = append(templates, t.URITemplate.Raw())
		}

		return resources, templates
	}

	for name, c := range map[string]*client.Client{"operator": local, "connection with all data": allData} {
		resources, templates := listed(c)
		assert.ElementsMatch(t, []string{"datasources://list", "datasources://clickhouse", "datasources://prometheus"}, resources, name)
		assert.Equal(t, []string{"clickhouse://tables/{cluster}"}, templates, name)

		_, err := c.ReadResource(ctx, read("datasources://clickhouse"))
		require.NoError(t, err, name)

		_, err = c.ReadResource(ctx, read("clickhouse://tables/xatu"))
		require.NoError(t, err, name)
	}

	resources, templates := listed(noData)
	assert.ElementsMatch(t, []string{"datasources://list", "datasources://clickhouse", "datasources://prometheus"}, resources)
	assert.Empty(t, templates, "a connection without ClickHouse listed its schema templates")

	upstream.take()

	_, err := noData.ReadResource(ctx, read("clickhouse://tables/xatu"))
	require.ErrorContains(t, err, `may not query clickhouse datasource "xatu"`)
	assert.Empty(t, upstream.take(), "a refused resource read reached the proxy")

	const (
		listOK     = "resources.list failed=false denied=false"
		readOK     = "resources.read failed=false denied=false"
		readDenied = "resources.read failed=false denied=true"
	)

	assert.Equal(t, []string{listOK, listOK, readOK, readOK}, everything.take())
	assert.Equal(t, []string{listOK, listOK, readDenied}, nothing.take())
}

func TestMCPResourcesFailClosedAndStayWithinTheirLimit(t *testing.T) {
	t.Parallel()

	svc := parityService(t, &parityUpstream{}, true)
	resource.RegisterDatasourcesResources(svc.log, svc.resourceRegistry, svc.callerDatasources)
	svc.resourceRegistry.RegisterStatic(types.StaticResource{
		Resource: mcp.NewResource("docs://large", "Large"),
		Handler: func(context.Context, string) (string, error) {
			return strings.Repeat("x", delegatedResponseLimit+1), nil
		},
	})

	operator, _ := connectMCP(t, localMCPHandler(svc))

	_, err := operator.ReadResource(context.Background(), mcp.ReadResourceRequest{Params: mcp.ReadResourceParams{URI: "docs://large"}})
	require.ErrorContains(t, err, "result too large", "an operator read a resource over the result limit")

	failing := parityService(t, &parityUpstream{}, true)
	failing.resourceRegistry = nil
	hooks := failing.resourceHooks()

	for name, ctx := range map[string]context.Context{
		"a caller without authority":      context.Background(),
		"a caller whose list call failed": operatorContext(),
	} {
		resources := &mcp.ListResourcesResult{Resources: []mcp.Resource{
			mcp.NewResource("skill://panda/SKILL.md", "panda"),
			mcp.NewResource("datasources://clickhouse", "ClickHouse"),
		}}
		hooks.OnAfterListResources[0](ctx, nil, &mcp.ListResourcesRequest{}, resources)
		assert.Equal(t, []string{"skill://panda/SKILL.md"}, resourceURIs(resources.Resources), name)

		templates := &mcp.ListResourceTemplatesResult{ResourceTemplates: []mcp.ResourceTemplate{
			mcp.NewResourceTemplate("clickhouse://tables/{cluster}", "Tables"),
		}}
		hooks.OnAfterListResourceTemplates[0](ctx, nil, &mcp.ListResourceTemplatesRequest{}, templates)
		assert.Empty(t, templates.ResourceTemplates, name)
	}
}

func resourceURIs(resources []mcp.Resource) []string {
	uris := make([]string, 0, len(resources))
	for _, r := range resources {
		uris = append(uris, r.URI)
	}

	return uris
}

func operationStatus(err error) int {
	var failed *operations.Error
	if errors.As(err, &failed) {
		return failed.Status
	}

	return 0
}

func TestOperationsRefuseCallersWithoutAuthority(t *testing.T) {
	t.Parallel()

	for name, authorityFor := range map[string]func(*service) context.Context{
		"no authority": func(*service) context.Context { return context.Background() },
		"a person":     func(*service) context.Context { return withAuthority(context.Background(), personAuthority("alice")) },
	} {
		upstream := &parityUpstream{}
		svc := parityService(t, upstream, true)

		registry, err := svc.operationRegistry()
		if err != nil {
			t.Fatal(err)
		}

		for _, def := range registry.Definitions() {
			body, _ := json.Marshal(operations.Request{Args: paritySampleArgs(def.ID)})

			if _, err := svc.execute(authorityFor(svc), def.ID, body); operationStatus(err) != http.StatusUnauthorized && operationStatus(err) != http.StatusForbidden {
				t.Errorf("%s ran %s: %v", name, def.ID, err)
			}
		}

		if calls := upstream.take(); len(calls) > 0 {
			t.Errorf("%s reached upstream: %v", name, calls)
		}
	}
}

func TestConnectionsRunOnlyAgentOperationsTheirGrantCovers(t *testing.T) {
	t.Parallel()

	upstream := &parityUpstream{}
	svc := parityService(t, upstream, true)
	empty := withAuthority(context.Background(), testConnection(svc, grant.Permissions{}, nil))

	registry, err := svc.operationRegistry()
	if err != nil {
		t.Fatal(err)
	}

	for _, def := range registry.Definitions() {
		body, _ := json.Marshal(operations.Request{Args: paritySampleArgs(def.ID)})
		_, err := svc.execute(empty, def.ID, body)
		status := operationStatus(err)

		switch {
		case !def.Agent && status != http.StatusNotFound && status != http.StatusForbidden:
			t.Errorf("an empty grant ran %s, which agents are not offered: %v", def.ID, err)
		case def.Agent && def.Needs != operations.NeedsNothing && status != http.StatusForbidden:
			t.Errorf("an empty grant ran %s, which needs %+v: %v", def.ID, def.Needs, err)
		}
	}

	for _, call := range upstream.take() {
		if strings.Contains(call, "hosted.proxy/") && !strings.Contains(call, "hosted.proxy/datasources?") {
			t.Errorf("an empty grant reached the proxy: %s", call)
		}
	}
}

func TestOnlyTheOperatorRunsOperatorOperations(t *testing.T) {
	t.Parallel()

	registry, err := parityService(t, &parityUpstream{}, true).operationRegistry()
	if err != nil {
		t.Fatal(err)
	}

	var operatorOnly []string

	for _, def := range registry.Definitions() {
		if def.Operator {
			operatorOnly = append(operatorOnly, def.ID)
		}
	}

	if !slices.Equal(operatorOnly, []string{operations.DevnetRequest.ID, operations.DevnetToken.ID, operations.EthNodeBeaconPost.ID}) {
		t.Fatalf("operator-only operations = %v", operatorOnly)
	}

	for _, id := range operatorOnly {
		upstream := &parityUpstream{}
		svc := parityService(t, upstream, true)
		body, _ := json.Marshal(operations.Request{Args: paritySampleArgs(id)})

		everything := grant.Permissions{AllData: true, Workflows: []string{"deploy"}, Features: []string{proxy.FeatureEthNode, "spamoor", "assertoor", "upgradoor", "devnet-token"}}
		if _, err := svc.execute(withAuthority(context.Background(), testConnection(svc, everything, nil)), id, body); operationStatus(err) != http.StatusForbidden {
			t.Errorf("a connection with every grant ran %s: %v", id, err)
		}

		if calls := upstream.take(); slices.ContainsFunc(calls, func(c string) bool { return !strings.Contains(c, "/datasources?") }) {
			t.Errorf("%s reached upstream for a connection: %v", id, calls)
		}

		media, err := svc.execute(operatorContext(), id, body)
		if err != nil || media.Status >= http.StatusBadRequest {
			t.Errorf("the operator could not run %s: %v", id, err)
		}

		if calls := upstream.take(); !slices.ContainsFunc(calls, func(c string) bool {
			return strings.Contains(c, `auth="Bearer server-token"`) && !strings.Contains(c, "/datasources?")
		}) {
			t.Errorf("%s did not reach upstream with the server's credentials for the operator: %v", id, calls)
		}
	}
}

func TestProxyCallsNeverFallBackToTheServersCredentials(t *testing.T) {
	t.Parallel()

	upstream := &parityUpstream{}
	svc := parityService(t, upstream, true)
	everything := grant.Permissions{AllData: true}

	noAudience := testConnection(svc, everything, nil)
	noAudience.proxy.audiences = map[string]string{}

	failingDelegate := testConnection(svc, everything, nil)
	failingDelegate.proxy.delegate = func(context.Context, string) (http.Header, error) { return nil, errors.New("grant revoked") }

	for name, ctx := range map[string]context.Context{
		"no authority":           context.Background(),
		"a person":               withAuthority(context.Background(), personAuthority("alice")),
		"a proxy without agents": withAuthority(context.Background(), noAudience),
		"a revoked grant":        withAuthority(context.Background(), failingDelegate),
	} {
		_, status, _, err := svc.proxyRequest(ctx, http.MethodGet, "/beacon/testnet/node-1/eth/v1/node/version", nil, nil)
		if err == nil || (status != http.StatusUnauthorized && status != http.StatusForbidden) {
			t.Errorf("%s: status %d, error %v; want a refusal", name, status, err)
		}
	}

	if calls := upstream.take(); len(calls) > 0 {
		t.Fatalf("refused proxy calls reached upstream: %v", calls)
	}

	if _, _, _, err := svc.proxyRequest(connectionContext(svc), http.MethodGet, "/beacon/testnet/node-1/eth/v1/node/version", nil, nil); err != nil {
		t.Fatal(err)
	}

	if calls := upstream.take(); len(calls) != 1 || !strings.Contains(calls[0], `auth="Bearer person-token"`) || !strings.Contains(calls[0], `delegation="assertion-for-hosted"`) {
		t.Fatalf("a connection's proxy call = %v, want the person's token and the grant's assertion", calls)
	}
}

func TestExecutionRPCOnlyPassesReadMethods(t *testing.T) {
	t.Parallel()

	upstream := &parityUpstream{}
	svc := parityService(t, upstream, true)
	trusted := localMCPHandler(svc)

	call := func(method string) int {
		body, _ := json.Marshal(operations.Request{Args: map[string]any{"network": "testnet", "instance": "node-1", "method": method, "params": []any{"0x00"}}})
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v2/operations/ethnode.execution_rpc", strings.NewReader(string(body)))
		rec := httptest.NewRecorder()
		trusted.ServeHTTP(rec, req)

		return rec.Code
	}

	for _, method := range []string{"eth_sendRawTransaction", "eth_sendTransaction", "personal_unlockAccount", "admin_addPeer", "debug_setHead", "miner_start", "ETH_GETBALANCE"} {
		if status := call(method); status != http.StatusForbidden {
			t.Errorf("%s through the trusted listener: status %d, want 403", method, status)
		}
	}

	if calls := upstream.take(); len(calls) > 0 {
		t.Fatalf("write methods reached the node: %v", calls)
	}

	for _, method := range []string{"eth_getBalance", "eth_call", "debug_traceTransaction"} {
		if status := call(method); status != http.StatusOK {
			t.Errorf("%s through the trusted listener: status %d, want 200", method, status)
		}
	}

	if calls := upstream.take(); len(calls) != 3 {
		t.Fatalf("read methods reached the node %d times, want 3: %v", len(calls), calls)
	}

	agent, _ := connectMCP(t, connectionMCPHandler(svc, grant.Permissions{Features: []string{proxy.FeatureEthNode}}))

	text, isErr := callTool(t, agent, "query", map[string]any{
		"operation": "ethnode.execution_rpc",
		"args":      map[string]any{"network": "testnet", "instance": "node-1", "method": "eth_sendRawTransaction", "params": []any{"0x00"}},
	})
	if !isErr || !strings.Contains(text, "eth_sendRawTransaction") {
		t.Fatalf("a connection sent eth_sendRawTransaction: %q (error %v)", text, isErr)
	}

	if calls := upstream.take(); slices.ContainsFunc(calls, func(c string) bool { return strings.Contains(c, "/execution/") }) {
		t.Fatalf("a connection's write method reached the node: %v", calls)
	}
}

func TestGrantsAreCheckedAgainstTheTargetTheOperationResolves(t *testing.T) {
	t.Parallel()

	upstream := &parityUpstream{}
	svc := parityService(t, upstream, true)

	call := func(perms grant.Permissions, id, args string) int {
		h := publicTestHandler(svc, asTestConnection(testConnection(svc, perms, nil)))
		req := httptest.NewRequest(http.MethodPost, "/api/v2/operations/"+id, strings.NewReader(`{"args":`+args+`}`))
		req.Header.Set("Content-Type", "application/json")

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		return rec.Code
	}

	deploy := grant.Permissions{Workflows: []string{"deploy"}}
	otherBench := grant.Permissions{Datasources: []string{"benchmarkoor/other"}}
	bench := grant.Permissions{Datasources: []string{"benchmarkoor/bench"}}

	for _, tc := range []struct {
		name    string
		perms   grant.Permissions
		id      string
		args    string
		reaches bool
	}{
		{"granted workflow", deploy, "workflows.dispatch", `{"workflow":"deploy"}`, true},
		{"workflow key in another case", deploy, "workflows.dispatch", `{"Workflow":"release"}`, false},
		{"workflow key with a Kelvin sign after the granted one", deploy, "workflows.dispatch", `{"workflow":"deploy","wor\u212aflow":"release"}`, false},
		{"workflow key with a Kelvin sign before the granted one", deploy, "workflows.dispatch", `{"wor\u212aflow":"release","workflow":"deploy"}`, false},
		{"granted default datasource", bench, "benchmarkoor.list_runs", `{}`, true},
		{"ungranted default datasource", otherBench, "benchmarkoor.list_runs", `{}`, false},
		{"ungranted named datasource", otherBench, "benchmarkoor.list_runs", `{"datasource":"bench"}`, false},
	} {
		upstream.take()

		status := call(tc.perms, tc.id, tc.args)
		reached := len(upstream.take()) > 0

		if tc.reaches && (status != http.StatusOK || !reached) {
			t.Errorf("%s: status %d, reached proxy %v; want 200 through the proxy", tc.name, status, reached)
		}

		if !tc.reaches && (status != http.StatusForbidden || reached) {
			t.Errorf("%s: status %d, reached proxy %v; want 403 before the proxy", tc.name, status, reached)
		}
	}
}

func TestBenchmarkoorLinksAreCheckedAgainstTheDatasourceTheyResolve(t *testing.T) {
	t.Parallel()

	svc := hostedTestService(t, &parityUpstream{}, []proxy.ClientRoute{{
		Name: "hosted",
		Client: &routingProxyClient{url: "https://hosted.proxy", token: "server-token", benchmarkoor: []types.DatasourceInfo{
			{Type: "benchmarkoor", Name: "bench", Metadata: map[string]string{"ui_url": "https://bench.example"}},
		}},
	}})

	bench := grant.Permissions{Datasources: []string{"benchmarkoor/bench"}}
	other := grant.Permissions{Datasources: []string{"benchmarkoor/other"}}

	for id, idArg := range map[string]string{"benchmarkoor.link_run": `"run_id":"r1"`, "benchmarkoor.link_suite": `"suite_hash":"s1"`} {
		for _, tc := range []struct {
			name  string
			perms grant.Permissions
			args  string
			want  int
		}{
			{"granted default datasource", bench, `{` + idArg + `}`, http.StatusOK},
			{"ungranted default datasource", other, `{` + idArg + `}`, http.StatusForbidden},
			{"ungranted named datasource", other, `{"datasource":"bench",` + idArg + `}`, http.StatusForbidden},
			{"datasource that is not a string", other, `{"datasource":5,` + idArg + `}`, http.StatusBadRequest},
		} {
			h := publicTestHandler(svc, asTestConnection(testConnection(svc, tc.perms, nil)))
			req := httptest.NewRequest(http.MethodPost, "/api/v2/operations/"+id, strings.NewReader(`{"args":`+tc.args+`}`))
			req.Header.Set("Content-Type", "application/json")

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.want {
				t.Errorf("%s %s: status %d, want %d: %s", id, tc.name, rec.Code, tc.want, rec.Body.String())
			}
		}
	}
}

func TestConnectionsNeverReachTheDevnetTokenRoute(t *testing.T) {
	t.Parallel()

	upstream := &parityUpstream{}
	svc := parityService(t, upstream, true)

	for name, features := range map[string][]string{
		"route name":   {handlers.DevnetTokenRoute},
		"feature name": {proxy.FeatureDevnetToken},
	} {
		ctx := withAuthority(context.Background(), testConnection(svc, grant.Permissions{AllData: true, Features: features}, nil))
		upstream.take()

		_, status, _, err := svc.proxyDatasourceRequest(ctx, "devnet", handlers.DevnetTokenRoute, http.MethodPost, "/devnet/token/devnet-a", nil, nil)
		if status != http.StatusForbidden || err == nil {
			t.Errorf("a connection granted the %s minted a devnet token: status %d, err %v", name, status, err)
		}

		if calls := upstream.take(); slices.ContainsFunc(calls, func(c string) bool { return strings.Contains(c, "/devnet/token/") }) {
			t.Errorf("a connection granted the %s reached the token route: %v", name, calls)
		}
	}

	ctx := withAuthority(context.Background(), operatorAuthority())
	if _, status, _, err := svc.proxyDatasourceRequest(ctx, "devnet", handlers.DevnetTokenRoute, http.MethodPost, "/devnet/token/devnet-a", nil, nil); err != nil || status != http.StatusOK {
		t.Errorf("the operator could not mint: status %d, err %v", status, err)
	}
}

func TestDevnetRelaysNeedTheirOwnFeature(t *testing.T) {
	t.Parallel()

	upstream := &parityUpstream{}
	svc := parityService(t, upstream, true)

	for _, tc := range []struct {
		name    string
		perms   grant.Permissions
		reaches bool
	}{
		{"the relay's feature", grant.Permissions{Features: []string{"spamoor"}}, true},
		{"another relay's feature", grant.Permissions{Features: []string{"assertoor"}}, false},
		{"all data", grant.Permissions{AllData: true}, false},
		{"the relay as a datasource", grant.Permissions{Datasources: []string{"devnet/spamoor"}}, false},
	} {
		ctx := withAuthority(context.Background(), testConnection(svc, tc.perms, nil))
		upstream.take()

		_, status, _, err := svc.proxyDatasourceRequest(ctx, "devnet", "spamoor", http.MethodGet, "/devnet/spamoor/devnet-a/api/spammers", nil, nil)
		reached := slices.ContainsFunc(upstream.take(), func(c string) bool { return strings.Contains(c, "/devnet/spamoor/") })

		if tc.reaches && (err != nil || !reached) {
			t.Errorf("%s: status %d, err %v, reached %v; want the relay", tc.name, status, err, reached)
		}

		if !tc.reaches && (status != http.StatusForbidden || reached) {
			t.Errorf("%s: status %d, reached %v; want 403 before the relay", tc.name, status, reached)
		}
	}
}
