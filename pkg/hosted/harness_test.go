package hosted

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/hosted/hostedtest"
	"github.com/ethpandaops/panda/pkg/proxy"
)

const (
	testBaseURL       = "http://localhost:2480"
	testRedirectURI   = "http://127.0.0.1:9999/cb"
	upstreamClient    = "panda-hosted"
	adminGroup        = "admins"
	testProxyAudience = "panda-proxy"
)

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.DiscardHandler))
	os.Exit(m.Run())
}

type proxyCall struct {
	Path   string
	Bearer string
	Client string      `json:"client_id"`
	Grant  string      `json:"grant_id"`
	Perm   Permissions `json:"perm"`
}

func assertionClaims(t *testing.T, assertion string) proxyCall {
	t.Helper()

	parts := strings.Split(assertion, ".")
	require.Len(t, parts, 3)

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)

	var call proxyCall
	require.NoError(t, json.Unmarshal(payload, &call))

	return call
}

type fakeProxy struct {
	mu    sync.Mutex
	calls []proxyCall
}

func (p *fakeProxy) recorded() []proxyCall {
	p.mu.Lock()
	defer p.mu.Unlock()

	return slices.Clone(p.calls)
}

func newFakeProxy(t *testing.T) (*httptest.Server, *fakeProxy) {
	t.Helper()

	fp := &fakeProxy{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := proxyCall{Path: r.URL.Path, Bearer: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")}
		if parts := strings.Split(r.Header.Get(proxy.DelegationHeader), "."); len(parts) == 3 {
			payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
			_ = json.Unmarshal(payload, &call)
		}

		fp.mu.Lock()
		fp.calls = append(fp.calls, call)
		fp.mu.Unlock()

		switch r.URL.Path {
		case "/access":
			_, _ = w.Write([]byte(`{
				"datasources":[
					{"id":"clickhouse/xatu","type":"clickhouse","name":"xatu"},
					{"id":"prometheus/metrics","type":"prometheus","name":"metrics"}
				],
				"workflows":[{"id":"deploy","name":"example/app/deploy.yml","description":"Deploy"}],
				"features":["ethnode","faucet"]
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	return srv, fp
}

type testEnv struct {
	t       *testing.T
	svc     *Service
	idp     *hostedtest.IdP
	proxy   *fakeProxy
	handler http.Handler
}

func newTestEnv(t *testing.T, configure ...func(*Config)) *testEnv {
	t.Helper()

	dbURL := hostedtest.DatabaseURL(t)
	idp := hostedtest.NewIdP(t, upstreamClient)
	proxySrv, fp := newFakeProxy(t)

	cfg := Config{
		BaseURL:        testBaseURL,
		DatabaseURL:    dbURL,
		SigningKeyFile: hostedtest.SigningKeyFile(t),
		EncryptionKey:  hostedtest.EncryptionKey(),
		Upstream:       UpstreamConfig{IssuerURL: idp.URL(), ClientID: upstreamClient, ClientSecret: "secret"},
		Admins:         AdminsConfig{Groups: []string{adminGroup}},
	}

	for _, c := range configure {
		c(&cfg)
	}

	log := logrus.New()
	log.SetOutput(io.Discard)

	svc, err := New(context.Background(), cfg, Options{Log: log, ProxyURL: proxySrv.URL, ProxyAudience: testProxyAudience})
	require.NoError(t, err)
	t.Cleanup(svc.Close)

	r := chi.NewRouter()
	svc.Routes(r)
	r.With(svc.AgentMiddleware).Get("/test/whoami", func(w http.ResponseWriter, r *http.Request) {
		conn, _ := grant.ConnectionFrom(r.Context())
		writeJSON(w, http.StatusOK, conn)
	})
	r.With(svc.AgentMiddleware).Get("/test/proxy", func(w http.ResponseWriter, r *http.Request) {
		conn, _ := grant.ConnectionFrom(r.Context())

		headers, err := conn.ProxyHeaders(r.Context(), testProxyAudience)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
			return
		}

		writeJSON(w, http.StatusOK, map[string]string{
			"authorization": headers.Get("Authorization"),
			"delegation":    headers.Get(proxy.DelegationHeader),
		})
	})

	r.With(svc.AgentMiddleware).Post("/test/use/{operation}", func(w http.ResponseWriter, r *http.Request) {
		conn, _ := grant.ConnectionFrom(r.Context())
		conn.Record(r.Context(), chi.URLParam(r, "operation"), r.URL.Query().Has("failed"), r.URL.Query().Has("denied"))
		w.WriteHeader(http.StatusNoContent)
	})

	r.With(svc.PersonMiddleware).Get("/test/person/{grant}", func(w http.ResponseWriter, r *http.Request) {
		principal, _ := grant.PersonFrom(r.Context())

		conn, err := svc.Connection(r.Context(), principal, chi.URLParam(r, "grant"))
		if err != nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
			return
		}

		headers, err := conn.ProxyHeaders(r.Context(), testProxyAudience)
		if err != nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
			return
		}

		writeJSON(w, http.StatusOK, map[string]string{"delegation": headers.Get(proxy.DelegationHeader)})
	})

	return &testEnv{t: t, svc: svc, idp: idp, proxy: fp, handler: r}
}

type testRequest struct {
	method  string
	target  string
	form    url.Values
	json    any
	cookies []*http.Cookie
	headers map[string]string
	remote  string
}

func (e *testEnv) do(req testRequest) *httptest.ResponseRecorder {
	e.t.Helper()

	var body io.Reader

	switch {
	case req.form != nil:
		body = strings.NewReader(req.form.Encode())
	case req.json != nil:
		data, err := json.Marshal(req.json)
		require.NoError(e.t, err)

		body = strings.NewReader(string(data))
	}

	r := httptest.NewRequest(req.method, req.target, body)

	switch {
	case req.form != nil:
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	case req.json != nil:
		r.Header.Set("Content-Type", "application/json")
	}

	for _, c := range req.cookies {
		r.AddCookie(c)
	}

	for k, v := range req.headers {
		r.Header.Set(k, v)
	}

	if req.remote != "" {
		r.RemoteAddr = req.remote
	}

	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, r)

	return rec
}

func (e *testEnv) login(sub string) *http.Cookie {
	e.t.Helper()

	return hostedtest.Login(e.t, e.handler, e.idp, sub)
}

func (e *testEnv) web(method, path string, session *http.Cookie, body any) *httptest.ResponseRecorder {
	e.t.Helper()

	return e.do(testRequest{
		method: method, target: "/api/hosted/v1" + path, json: body,
		cookies: []*http.Cookie{session}, headers: map[string]string{csrfHeader: "1"},
	})
}

func decodeJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()

	var v T
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &v), rec.Body.String())

	return v
}

func (e *testEnv) register(redirectURIs ...string) string {
	e.t.Helper()

	rec := e.do(testRequest{
		method: http.MethodPost, target: "/oauth/register",
		json: map[string]any{"client_name": "Test agent", "redirect_uris": redirectURIs},
	})
	require.Equal(e.t, http.StatusCreated, rec.Code, rec.Body.String())

	return decodeJSON[map[string]any](e.t, rec)["client_id"].(string)
}

type pkce struct {
	verifier  string
	challenge string
}

func newPKCE() pkce {
	verifier := randomToken(32)
	sum := sha256.Sum256([]byte(verifier))

	return pkce{verifier: verifier, challenge: base64.RawURLEncoding.EncodeToString(sum[:])}
}

func (e *testEnv) authorize(params url.Values) *httptest.ResponseRecorder {
	e.t.Helper()

	return e.do(testRequest{method: http.MethodGet, target: "/authorize?" + params.Encode()})
}

func authorizeParams(clientID string, p pkce, scope string) url.Values {
	v := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {testRedirectURI},
		"response_type":         {"code"},
		"state":                 {"st"},
		"code_challenge":        {p.challenge},
		"code_challenge_method": {"S256"},
	}

	if scope != "" {
		v.Set("scope", scope)
	}

	return v
}

func (e *testEnv) consentID(params url.Values) string {
	e.t.Helper()

	rec := e.authorize(params)
	require.Equal(e.t, http.StatusFound, rec.Code, rec.Body.String())

	loc := rec.Header().Get("Location")
	require.True(e.t, strings.HasPrefix(loc, consentPath), loc)

	return strings.TrimPrefix(loc, consentPath)
}

var allData = Permissions{AllData: true}

func (e *testEnv) decideConsent(session *http.Cookie, id, decision string) *httptest.ResponseRecorder {
	e.t.Helper()

	return e.web(http.MethodPost, "/consent/"+id, session, map[string]any{"decision": decision, "permissions": allData})
}

func (e *testEnv) followCallback(redirectURL string) *url.URL {
	e.t.Helper()

	rec := e.do(testRequest{method: http.MethodGet, target: redirectURL})
	require.Equal(e.t, http.StatusFound, rec.Code, rec.Body.String())

	loc, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(e.t, err)

	return loc
}

func (e *testEnv) authCode(session *http.Cookie, clientID string, p pkce, scope string) string {
	e.t.Helper()

	id := e.consentID(authorizeParams(clientID, p, scope))

	rec := e.decideConsent(session, id, "allow")
	require.Equal(e.t, http.StatusOK, rec.Code, rec.Body.String())

	loc := e.followCallback(decodeJSON[map[string]string](e.t, rec)["redirect_url"])
	require.NotEmpty(e.t, loc.Query().Get("code"), loc.String())

	return loc.Query().Get("code")
}

func (e *testEnv) exchangeCode(clientID, code string, p pkce) *httptest.ResponseRecorder {
	e.t.Helper()

	return e.do(testRequest{method: http.MethodPost, target: "/oauth/token", form: url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {testRedirectURI},
		"client_id": {clientID}, "code_verifier": {p.verifier},
	}})
}

type tokenResponse = hostedtest.Tokens

func (e *testEnv) codeTokens(session *http.Cookie, clientID string, scope string) tokenResponse {
	e.t.Helper()

	p := newPKCE()
	code := e.authCode(session, clientID, p, scope)

	rec := e.exchangeCode(clientID, code, p)
	require.Equal(e.t, http.StatusOK, rec.Code, rec.Body.String())

	return decodeJSON[tokenResponse](e.t, rec)
}

func (e *testEnv) refresh(clientID, refreshToken string, extra url.Values) *httptest.ResponseRecorder {
	e.t.Helper()

	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}, "client_id": {clientID}}
	for k, v := range extra {
		form[k] = v
	}

	return e.do(testRequest{method: http.MethodPost, target: "/oauth/token", form: form})
}

type deviceStart struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
}

func (e *testEnv) startDevice() deviceStart {
	e.t.Helper()

	rec := e.do(testRequest{method: http.MethodPost, target: "/device_authorization", form: url.Values{
		"client_id": {deviceClientID}, "scope": {"offline_access"}, "agent_name": {"Shell agent"},
	}})
	require.Equal(e.t, http.StatusOK, rec.Code, rec.Body.String())

	return decodeJSON[deviceStart](e.t, rec)
}

func (e *testEnv) deviceToken(deviceCode string) *httptest.ResponseRecorder {
	e.t.Helper()

	return e.do(testRequest{method: http.MethodPost, target: "/oauth/token", form: url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {deviceCode}, "client_id": {deviceClientID},
	}})
}

func (e *testEnv) deviceTokens(session *http.Cookie, permissions Permissions) tokenResponse {
	e.t.Helper()

	return hostedtest.DeviceTokens(e.t, e.handler, session, permissions)
}

func (e *testEnv) use(accessToken, operation, outcome string) {
	e.t.Helper()

	target := "/test/use/" + operation
	if outcome != "" {
		target += "?" + outcome
	}

	rec := e.do(testRequest{method: http.MethodPost, target: target, headers: map[string]string{"Authorization": "Bearer " + accessToken}})
	require.Equal(e.t, http.StatusNoContent, rec.Code, rec.Body.String())
}

func (e *testEnv) whoami(accessToken string) *httptest.ResponseRecorder {
	e.t.Helper()

	return e.do(testRequest{method: http.MethodGet, target: "/test/whoami", headers: map[string]string{"Authorization": "Bearer " + accessToken}})
}

func (e *testEnv) exec(sql string, args ...any) {
	e.t.Helper()

	_, err := e.svc.store.db.Exec(context.Background(), sql, args...)
	require.NoError(e.t, err)
}

func decodedEncryptionKey(t *testing.T, encoded string) []byte {
	t.Helper()

	key, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)

	return key
}

func (e *testEnv) count(sql string, args ...any) int {
	e.t.Helper()

	var n int
	require.NoError(e.t, e.svc.store.db.QueryRow(context.Background(), sql, args...).Scan(&n))

	return n
}
