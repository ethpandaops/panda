package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/hosted/hostedtest"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/searchsvc"
	"github.com/ethpandaops/panda/pkg/types"
)

const hostedAudience = "panda-proxy"

type hostedListener struct {
	t        *testing.T
	svc      *service
	handler  http.Handler
	idp      *hostedtest.IdP
	upstream *parityUpstream
	db       *pgx.Conn
	seen     int64
}

func newHostedListener(t *testing.T) *hostedListener {
	t.Helper()

	dbURL := hostedtest.DatabaseURL(t)
	idp := hostedtest.NewIdP(t, "panda-hosted")

	access := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{
			"datasources":[
				{"id":"clickhouse/xatu","type":"clickhouse","name":"xatu"},
				{"id":"prometheus/metrics","type":"prometheus","name":"metrics"}
			],
			"workflows":[{"id":"deploy","name":"example/app/deploy.yml","description":"Deploy"}],
			"features":["ethnode","faucet","uploads"]
		}`))
	}))
	t.Cleanup(access.Close)

	log := logrus.New()
	log.SetOutput(io.Discard)

	h, err := hosted.New(context.Background(), hosted.Config{
		BaseURL:        "http://localhost:2480",
		DatabaseURL:    dbURL,
		SigningKeyFile: hostedtest.SigningKeyFile(t),
		EncryptionKey:  hostedtest.EncryptionKey(),
		Upstream:       hosted.UpstreamConfig{IssuerURL: idp.URL(), ClientID: "panda-hosted", ClientSecret: "secret"},
	}, hosted.Options{Log: log, ProxyURL: access.URL, ProxyAudience: hostedAudience})
	require.NoError(t, err)
	t.Cleanup(h.Close)

	upstream := &parityUpstream{}
	svc := parityService(t, upstream, true)
	svc.delegationAudiences = map[string]string{"https://hosted.proxy": hostedAudience}
	svc.listeners.Public = &PublicListener{URL: h.BaseURL(), Identity: h}
	svc.mcpServer = svc.newAgentMCPServer()
	svc.connectionMCP = svc.buildConnectionMCP()
	handler := svc.publicHandler(h)

	db, err := pgx.Connect(context.Background(), dbURL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close(context.Background()) })

	return &hostedListener{t: t, svc: svc, handler: handler, idp: idp, upstream: upstream, db: db}
}

func (l *hostedListener) person(sub string) *http.Cookie {
	l.t.Helper()

	l.idp.AddUser(sub)

	return hostedtest.Login(l.t, l.handler, l.idp, sub)
}

func (l *hostedListener) connect(session *http.Cookie, perms grant.Permissions) string {
	l.t.Helper()

	return hostedtest.DeviceTokens(l.t, l.handler, session, perms).AccessToken
}

func (l *hostedListener) serve(r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	l.handler.ServeHTTP(rec, r)

	return rec
}

func (l *hostedListener) operation(token, id string, args map[string]any) *httptest.ResponseRecorder {
	l.t.Helper()

	body, err := json.Marshal(map[string]any{"args": args})
	require.NoError(l.t, err)

	r := httptest.NewRequest(http.MethodPost, "/api/v2/operations/"+id, strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)

	return l.serve(r)
}

func (l *hostedListener) calls() []string {
	l.t.Helper()

	rows, err := l.db.Query(context.Background(),
		"SELECT id, operation, outcome FROM hosted_events WHERE kind = 'call' AND id > $1 ORDER BY id", l.seen)
	require.NoError(l.t, err)

	defer rows.Close()

	var calls []string

	for rows.Next() {
		var operation, outcome string

		require.NoError(l.t, rows.Scan(&l.seen, &operation, &outcome))
		calls = append(calls, operation+" "+outcome)
	}

	require.NoError(l.t, rows.Err())

	return calls
}

func (l *hostedListener) connectionID(session *http.Cookie) string {
	l.t.Helper()

	rec := hostedtest.Web(l.t, l.handler, http.MethodGet, "/api/hosted/v1/connections", session, nil)
	require.Equal(l.t, http.StatusOK, rec.Code, rec.Body.String())

	var listed struct {
		Connections []struct {
			ID string `json:"id"`
		} `json:"connections"`
	}
	require.NoError(l.t, json.Unmarshal(rec.Body.Bytes(), &listed))
	require.Len(l.t, listed.Connections, 1)

	return listed.Connections[0].ID
}

func assertDelegated(t *testing.T, upstream []string) {
	t.Helper()

	require.NotEmpty(t, upstream, "the call should reach the proxy")

	for _, line := range upstream {
		assert.NotContains(t, line, "server-token", "a connection's proxy call carried the server's credentials")
		assert.NotContains(t, line, `delegation=""`, "a connection's proxy call carried no delegation")
	}
}

func TestThePublicListenerAcceptsEachRouteOnlyWithItsCredential(t *testing.T) {
	t.Parallel()

	l := newHostedListener(t)
	alice := l.person("alice")
	bearer := l.connect(alice, grant.Permissions{AllData: true, Features: []string{proxy.FeatureUploads}})

	link := func() string {
		rec := l.operation(bearer, "uploads.create", map[string]any{"name": "probe.txt"})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var created operations.Upload
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))

		return strings.TrimPrefix(created.UploadURL, l.svc.listeners.Public.URL)
	}

	refused := func(code int) bool {
		return code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusFound
	}

	var got []string

	for _, rt := range l.svc.publicRoutes() {
		probe := func(target, credential string) int {
			req := httptest.NewRequest(routeMethod(rt), target, strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")

			switch credential {
			case "bearer":
				req.Header.Set("Authorization", "Bearer "+bearer)
			case "session":
				req.AddCookie(alice)
				req.Header.Set(hostedtest.CSRFHeader, "1")
			}

			return l.serve(req).Code
		}

		target := routeTarget(rt.pattern)
		none, withBearer, withSession := probe(target, ""), probe(target, "bearer"), probe(target, "session")

		var accepts credential

		switch {
		case strings.Contains(rt.pattern, "{token}"):
			if withBearer == http.StatusNotFound && withSession == http.StatusNotFound && probe(link(), "") == http.StatusOK {
				accepts = credUploadLink
			}
		case !refused(none):
			accepts = credAnyone
		case !refused(withBearer) && refused(withSession):
			accepts = credConnection
		case !refused(withSession) && refused(withBearer):
			accepts = credSession
		}

		assert.Equal(t, rt.credential, accepts, "%s %s (none %d, bearer %d, session %d)", rt.method, rt.pattern, none, withBearer, withSession)

		got = append(got, fmt.Sprintf("%s %s %s", rt.method, rt.pattern, accepts))
	}

	slices.Sort(got)

	assert.Equal(t, []string{
		"* /mcp connection",
		"GET /api/v1/search connection",
		"GET /api/v2/catalog connection",
		"GET /api/v2/search connection",
		"GET /health anyone",
		"GET /ready anyone",
		"GET /skills/* anyone",
		"GET /u/{id} session",
		"GET /u/{id}/raw session",
		"POST /api/v1/operations/{operationID} connection",
		"POST /api/v1/uploads/publish session",
		"POST /api/v2/operations/{operationID} connection",
		"PUT /upload/{token} upload link",
	}, got)

	for _, target := range []string{"/api/v1/infrastructure", "/api/v1/auth/status", "/sse", "/api/v1/search/runbooks"} {
		assert.Equal(t, http.StatusNotFound, l.serve(httptest.NewRequest(http.MethodGet, target, nil)).Code, "the public listener served operator route %s", target)
	}

	unauthenticated := l.serve(httptest.NewRequest(http.MethodPost, "/api/v2/operations/network.list", strings.NewReader(`{}`)))
	assert.Equal(t, http.StatusUnauthorized, unauthenticated.Code)
	assert.NotEmpty(t, unauthenticated.Header().Get("WWW-Authenticate"))
}

func TestConnectionsActWithTheirOwnGrantThroughThePublicListener(t *testing.T) {
	t.Parallel()

	l := newHostedListener(t)
	token := l.connect(l.person("alice"), grant.Permissions{Datasources: []string{"clickhouse/xatu"}})
	l.upstream.take()

	allowed := l.operation(token, "clickhouse.query", map[string]any{"datasource": "xatu", "sql": "SELECT 1"})
	assert.Equal(t, http.StatusOK, allowed.Code, allowed.Body.String())
	assertDelegated(t, l.upstream.take())

	other := l.operation(token, "prometheus.query", map[string]any{"datasource": "metrics", "query": "up"})
	assert.Equal(t, http.StatusForbidden, other.Code, other.Body.String())
	assert.Contains(t, other.Header().Get("WWW-Authenticate"), "insufficient_scope")
	assert.Empty(t, l.upstream.take(), "a refused call reached the proxy")

	trigger := l.operation(token, "workflows.dispatch", map[string]any{"workflow": "deploy"})
	assert.Equal(t, http.StatusForbidden, trigger.Code, trigger.Body.String())
	assert.Empty(t, l.upstream.take(), "a refused trigger reached the proxy")

	faucet := l.operation(token, "evm.faucet_start", nil)
	assert.Equal(t, http.StatusForbidden, faucet.Code, faucet.Body.String())
	assert.Empty(t, l.upstream.take(), "a refused faucet claim reached the proxy")

	for id, args := range map[string]map[string]any{
		"devnet.request":      {"network": "devnet-a", "service": "spamoor", "method": "GET", "path": "/"},
		"devnet.token":        {"network": "devnet-a"},
		"ethnode.beacon_post": paritySampleArgs("ethnode.beacon_post"),
		"evm.faucet":          paritySampleArgs("evm.faucet"),
	} {
		hidden := l.operation(token, id, args)
		assert.Equal(t, http.StatusNotFound, hidden.Code, "%s: %s", id, hidden.Body.String())
		assert.Empty(t, l.upstream.take(), "%s reached the proxy", id)
	}

	malformed := httptest.NewRequest(http.MethodPost, "/api/v2/operations/clickhouse.query", strings.NewReader("{"))
	malformed.Header.Set("Authorization", "Bearer "+token)
	assert.Equal(t, http.StatusBadRequest, l.serve(malformed).Code)

	search := httptest.NewRequest(http.MethodGet, "/api/v1/search?q=blocks", nil)
	search.Header.Set("Authorization", "Bearer "+token)
	assert.Equal(t, http.StatusOK, l.serve(search).Code)

	assert.Equal(t, []string{
		"clickhouse.query ok",
		"prometheus.query denied",
		"workflows.dispatch denied",
		"evm.faucet_start denied",
		"unknown error",
		"unknown error",
		"unknown error",
		"unknown error",
		"clickhouse.query error",
		"search ok",
	}, l.calls())
}

func TestUploadsActForTheConnectionThatMadeThem(t *testing.T) {
	t.Parallel()

	l := newHostedListener(t)
	alice, bob := l.person("alice"), l.person("bob")
	token := l.connect(alice, grant.Permissions{Features: []string{proxy.FeatureUploads}})

	created := l.operation(token, "uploads.create", map[string]any{"name": "report.txt", "content": "hello"})
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())

	var stored operations.Upload
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &stored))

	preview := func(session *http.Cookie, target string) int {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.AddCookie(session)

		return l.serve(r).Code
	}

	assert.Equal(t, http.StatusOK, preview(alice, stored.PreviewPath))
	assert.Equal(t, http.StatusOK, preview(alice, stored.PreviewPath+"/raw"))
	assert.Equal(t, http.StatusNotFound, preview(bob, stored.PreviewPath), "another person previewed the upload")
	assert.Equal(t, http.StatusNotFound, preview(bob, stored.PreviewPath+"/raw"), "another person read the upload")

	publish := func(session *http.Cookie) int {
		return hostedtest.Web(t, l.handler, http.MethodPost, "/api/v1/uploads/publish", session, map[string]string{"id": stored.ID}).Code
	}

	l.upstream.take()
	assert.Equal(t, http.StatusNotFound, publish(bob), "another person published the upload")
	assert.Empty(t, l.upstream.take())

	oversized := hostedtest.Web(t, l.handler, http.MethodPost, "/api/v1/uploads/publish", alice,
		map[string]string{"id": stored.ID, "visibility": strings.Repeat("x", publicRequestBodyLimit)})
	assert.Equal(t, http.StatusRequestEntityTooLarge, oversized.Code, "a session request over the body limit was read")
	assert.Empty(t, l.upstream.take(), "an oversized publish reached the proxy")

	chunked := httptest.NewRequest(http.MethodPost, "/api/v1/uploads/publish",
		strings.NewReader(`{"id":"`+stored.ID+`","visibility":"`+strings.Repeat("x", publicRequestBodyLimit)+`"}`))
	chunked.ContentLength = -1
	chunked.Header.Set("Content-Type", "application/json")
	chunked.Header.Set(hostedtest.CSRFHeader, "1")
	chunked.AddCookie(alice)
	assert.Equal(t, http.StatusRequestEntityTooLarge, l.serve(chunked).Code, "a session request over the body limit, sent without a length, was read")
	assert.Empty(t, l.upstream.take(), "an oversized publish reached the proxy")

	assert.Equal(t, http.StatusOK, publish(alice))
	assertDelegated(t, l.upstream.take())

	put := func(target string) int {
		return l.serve(httptest.NewRequest(http.MethodPut, target, strings.NewReader("data"))).Code
	}

	newLink := func() string {
		rec := l.operation(token, "uploads.create", map[string]any{"name": "big.bin"})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var link operations.Upload
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &link))

		u, err := url.Parse(link.UploadURL)
		require.NoError(t, err)

		return u.Path
	}

	first := newLink()
	assert.Equal(t, http.StatusOK, put(first))
	assert.Equal(t, http.StatusNotFound, put(first), "an upload link worked twice")

	second := newLink()
	l.calls()

	changed := hostedtest.Web(t, l.handler, http.MethodPatch, "/api/hosted/v1/connections/"+l.connectionID(alice), alice,
		map[string]any{"permissions": grant.Permissions{Datasources: []string{"clickhouse/xatu"}}})
	require.Equal(t, http.StatusOK, changed.Code, changed.Body.String())

	assert.Equal(t, http.StatusForbidden, put(second), "an upload link worked after its connection lost uploads")
	assert.Equal(t, []string{"uploads.upload_link denied"}, l.calls())

	connection := "/api/hosted/v1/connections/" + l.connectionID(alice)
	restored := hostedtest.Web(t, l.handler, http.MethodPatch, connection, alice,
		map[string]any{"permissions": grant.Permissions{Features: []string{proxy.FeatureUploads}}})
	require.Equal(t, http.StatusOK, restored.Code, restored.Body.String())

	waiting := newLink()

	revoked := hostedtest.Web(t, l.handler, http.MethodDelete, connection, alice, nil)
	require.Less(t, revoked.Code, http.StatusMultipleChoices, revoked.Body.String())

	l.upstream.take()
	assert.Equal(t, http.StatusForbidden, put(waiting), "an upload link worked after its connection was revoked")
	assert.Equal(t, http.StatusForbidden, publish(alice), "an upload was published after its connection was revoked")
	assert.Empty(t, l.upstream.take(), "a revoked connection's upload reached the proxy")
}

func TestHostedV1AnswersExactlyLikeV2(t *testing.T) {
	t.Parallel()

	l := newHostedListener(t)
	token := l.connect(l.person("alice"), grant.Permissions{Datasources: []string{"clickhouse/xatu"}})
	l.upstream.take()
	l.calls()

	send := func(method, target, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("User-Agent", "cached-agent/0.9")

		return l.serve(r)
	}

	for _, tc := range []struct {
		name, method, path, body string
		status                   int
	}{
		{"allowed", http.MethodPost, "/operations/clickhouse.query", `{"args":{"datasource":"xatu","sql":"SELECT 1"}}`, http.StatusOK},
		{"denied", http.MethodPost, "/operations/prometheus.query", `{"args":{"datasource":"metrics","query":"up"}}`, http.StatusForbidden},
		{"search", http.MethodGet, "/search?q=blocks", "", http.StatusOK},
	} {
		v2 := send(tc.method, "/api/v2"+tc.path, tc.body)
		v2Upstream, v2Calls := l.upstream.take(), l.calls()

		v1 := send(tc.method, "/api/v1"+tc.path, tc.body)
		v1Upstream, v1Calls := l.upstream.take(), l.calls()

		assert.Equal(t, tc.status, v2.Code, "%s on v2: %s", tc.name, v2.Body.String())
		assert.Equal(t, v2.Code, v1.Code, tc.name)
		assert.Equal(t, v2.Body.String(), v1.Body.String(), tc.name)
		assert.Equal(t, v2.Header().Get("WWW-Authenticate"), v1.Header().Get("WWW-Authenticate"), tc.name)
		assert.Len(t, v2Calls, 1, tc.name)
		assert.Equal(t, v2Calls, v1Calls, "%s records the same usage row", tc.name)
		assert.Len(t, v1Upstream, len(v2Upstream), tc.name)
	}

	var agent string

	require.NoError(t, l.db.QueryRow(context.Background(),
		"SELECT detail->>'user_agent' FROM hosted_events WHERE kind = 'call' ORDER BY id DESC LIMIT 1").Scan(&agent))
	assert.Equal(t, "cached-agent/0.9", agent, "a call's usage row keeps the client's User-Agent")
}

func TestConnectionSearchTakesTheSearchToolsFilters(t *testing.T) {
	t.Parallel()

	l := newHostedListener(t)
	token := l.connect(l.person("alice"), grant.Permissions{Datasources: []string{"clickhouse/xatu"}})
	l.calls()

	search := func(query string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/v2/search?"+query, nil)
		r.Header.Set("Authorization", "Bearer "+token)

		return l.serve(r)
	}

	for query, refusal := range map[string]string{
		"q=blocks&type=runbooks&category=blocks": `category is only supported with type="examples"`,
		"q=blocks&type=examples&fork=deneb":      `fork is only supported with type="consensus-specs"`,
		"q=blocks&type=pictures":                 "pictures",
		"q=blocks&limit=0":                       "limit must be a whole number",
		"q=blocks&limit=many":                    "limit must be a whole number",
	} {
		rec := search(query)
		assert.Equal(t, http.StatusBadRequest, rec.Code, query)
		var body struct {
			Error string `json:"error"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), query)
		assert.Contains(t, body.Error, refusal, query)
		assert.Equal(t, []string{"search error"}, l.calls(), query)
	}

	rec := search("q=clickhouse.query&type=examples&category=blocks&dataset=xatu&limit=3")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"id":"clickhouse.query"`)
	assert.Equal(t, []string{"search ok"}, l.calls())

	l.svc.searchService = searchsvc.New(
		stubExamples{{Example: types.Example{Name: "Count blocks"}, Score: 0.9}},
		module.NewRegistry(logrus.New()), nil, nil, nil, nil, nil, nil,
	)
	rec = search("q=clickhouse.query&type=examples")
	require.Equal(t, http.StatusOK, rec.Code)
	var result agentSearchResult
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
	require.NotNil(t, result.Examples)
	require.Len(t, result.Examples.Results, 1)
	assert.Equal(t, "Count blocks", result.Examples.Results[0].ExampleName)
	assert.Equal(t, []string{"search ok"}, l.calls())
}
