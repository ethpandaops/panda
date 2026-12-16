package hosted

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/proxy"
)

const (
	testDatabaseEnv   = "PANDA_HOSTED_TEST_DATABASE_URL"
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

func testDatabaseURL(t *testing.T) string {
	t.Helper()

	base := os.Getenv(testDatabaseEnv)
	if base == "" {
		t.Skipf("%s is not set", testDatabaseEnv)
	}

	ctx := context.Background()

	conn, err := pgx.Connect(ctx, base)
	require.NoError(t, err)

	schema := "t_" + strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(randomToken(9)))

	_, err = conn.Exec(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)

	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		_ = conn.Close(context.Background())
	})

	u, err := url.Parse(base)
	require.NoError(t, err)

	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()

	return u.String()
}

type fakeUser struct {
	groups  []string
	revoked bool
}

type fakeIdP struct {
	t      *testing.T
	server *httptest.Server
	key    *ecdsa.PrivateKey

	mu      sync.Mutex
	users   map[string]*fakeUser
	codes   map[string][2]string
	refresh map[string]string
	access  map[string]string

	opaqueAccess      bool
	refreshOmitsID    bool
	rotateRefresh     bool
	refreshDelay      time.Duration
	refreshCalls      int
	beforeRefreshFail func()
}

func newFakeIdP(t *testing.T) *fakeIdP {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	idp := &fakeIdP{
		t: t, key: key, users: map[string]*fakeUser{}, codes: map[string][2]string{},
		refresh: map[string]string{}, access: map[string]string{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                idp.server.URL,
			"authorization_endpoint":                idp.server.URL + "/authorize",
			"token_endpoint":                        idp.server.URL + "/token",
			"jwks_uri":                              idp.server.URL + "/jwks",
			"userinfo_endpoint":                     idp.server.URL + "/userinfo",
			"id_token_signing_alg_values_supported": []string{"ES256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: &key.PublicKey, KeyID: "idp", Algorithm: "ES256", Use: "sig"},
		}})
	})
	mux.HandleFunc("/token", idp.handleToken)
	mux.HandleFunc("/userinfo", idp.handleUserinfo)

	idp.server = httptest.NewServer(mux)
	t.Cleanup(idp.server.Close)

	return idp
}

func (f *fakeIdP) addUser(sub string, groups ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.users[sub] = &fakeUser{groups: groups}
}

func (f *fakeIdP) setGroups(sub string, groups ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.users[sub].groups = groups
}

func (f *fakeIdP) setRevoked(sub string, revoked bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.users[sub].revoked = revoked
}

func (f *fakeIdP) configure(fn func(*fakeIdP)) {
	f.mu.Lock()
	defer f.mu.Unlock()

	fn(f)
}

func (f *fakeIdP) refreshes() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.refreshCalls
}

func (f *fakeIdP) handleUserinfo(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	sub, ok := f.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"sub": sub, "preferred_username": sub, "name": strings.ToUpper(sub), "groups": f.users[sub].groups,
		"principal_type": "user", "principal_id": sub,
	})
}

func (f *fakeIdP) newCode(sub, nonce string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	code := randomToken(12)
	f.codes[code] = [2]string{sub, nonce}

	return code
}

func (f *fakeIdP) sign(claims jwt.MapClaims) string {
	tok := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	tok.Header["kid"] = "idp"

	s, err := tok.SignedString(f.key)
	require.NoError(f.t, err)

	return s
}

func (f *fakeIdP) handleToken(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()

	f.mu.Lock()
	isRefresh := r.PostForm.Get("grant_type") == "refresh_token"
	delay := f.refreshDelay

	if isRefresh {
		f.refreshCalls++
	}

	_, known := f.refresh[r.PostForm.Get("refresh_token")]
	hook := f.beforeRefreshFail
	f.mu.Unlock()

	if isRefresh {
		time.Sleep(delay)

		if !known && hook != nil {
			hook()
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	var sub, nonce, refresh string

	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		c, ok := f.codes[r.PostForm.Get("code")]
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})

			return
		}

		delete(f.codes, r.PostForm.Get("code"))
		sub, nonce = c[0], c[1]
		refresh = "rt-" + randomToken(12)
		f.refresh[refresh] = sub
	case "refresh_token":
		refresh = r.PostForm.Get("refresh_token")
		sub = f.refresh[refresh]

		if _, ok := f.refresh[refresh]; ok && f.rotateRefresh {
			delete(f.refresh, refresh)
			refresh = "rt-" + randomToken(12)
			f.refresh[refresh] = sub
		}
	}

	u, ok := f.users[sub]
	if !ok || u.revoked {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})

		return
	}

	now := time.Now()
	idClaims := jwt.MapClaims{
		"iss": f.server.URL, "aud": upstreamClient, "sub": sub, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		"preferred_username": sub, "name": strings.ToUpper(sub), "groups": u.groups,
		"principal_type": "user", "principal_id": sub,
	}

	if nonce != "" {
		idClaims["nonce"] = nonce
	}

	access := f.sign(jwt.MapClaims{"iss": f.server.URL, "sub": sub, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	if f.opaqueAccess {
		access = "opaque-" + randomToken(16)
	}

	f.access[access] = sub

	resp := map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    3600,
		"refresh_token": refresh,
	}

	if !isRefresh || !f.refreshOmitsID {
		resp["id_token"] = f.sign(idClaims)
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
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
	idp     *fakeIdP
	proxy   *fakeProxy
	handler http.Handler
}

func newTestEnv(t *testing.T, configure ...func(*Config)) *testEnv {
	t.Helper()

	dbURL := testDatabaseURL(t)
	idp := newFakeIdP(t)
	proxySrv, fp := newFakeProxy(t)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	der, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	keyFile := filepath.Join(t.TempDir(), "signing.pem")
	require.NoError(t, os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600))

	encKey := make([]byte, 32)
	_, _ = rand.Read(encKey)

	cfg := Config{
		BaseURL:        testBaseURL,
		DatabaseURL:    dbURL,
		SigningKeyFile: keyFile,
		EncryptionKey:  base64.StdEncoding.EncodeToString(encKey),
		Upstream:       UpstreamConfig{IssuerURL: idp.server.URL, ClientID: upstreamClient, ClientSecret: "secret"},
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
		caller, _ := CallerFrom(r.Context())
		writeJSON(w, http.StatusOK, caller)
	})
	r.With(svc.AgentMiddleware).Get("/test/proxy", func(w http.ResponseWriter, r *http.Request) {
		headers, err := ProxyHeaders(r.Context(), testProxyAudience)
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
		RecordUse(r.Context(), chi.URLParam(r, "operation"), r.URL.Query().Has("failed"), r.URL.Query().Has("denied"))
		w.WriteHeader(http.StatusNoContent)
	})

	r.With(svc.PersonMiddleware).Get("/test/person/{grant}", func(w http.ResponseWriter, r *http.Request) {
		principal, _ := PersonFrom(r.Context())

		ctx, err := svc.WithConnection(r.Context(), principal, chi.URLParam(r, "grant"))
		if err != nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
			return
		}

		headers, err := ProxyHeaders(ctx, testProxyAudience)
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

func cookieNamed(t *testing.T, rec *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()

	for _, c := range rec.Result().Cookies() {
		if c.Name == name && c.Value != "" {
			return c
		}
	}

	t.Fatalf("no %s cookie in response", name)

	return nil
}

func (e *testEnv) login(sub string) *http.Cookie {
	e.t.Helper()

	start := e.do(testRequest{method: http.MethodGet, target: "/auth/login"})
	require.Equal(e.t, http.StatusFound, start.Code)

	loc, err := url.Parse(start.Header().Get("Location"))
	require.NoError(e.t, err)

	code := e.idp.newCode(sub, loc.Query().Get("nonce"))

	cb := e.do(testRequest{
		method:  http.MethodGet,
		target:  "/auth/callback?" + url.Values{"code": {code}, "state": {loc.Query().Get("state")}}.Encode(),
		cookies: []*http.Cookie{cookieNamed(e.t, start, loginCookie)},
	})
	require.Equal(e.t, http.StatusFound, cb.Code, cb.Body.String())
	require.Equal(e.t, "/", cb.Header().Get("Location"))

	return cookieNamed(e.t, cb, sessionCookie)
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

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
}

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

	d := e.startDevice()

	rec := e.web(http.MethodPost, "/device/"+d.UserCode, session, map[string]any{"decision": "allow", "permissions": permissions})
	require.Equal(e.t, http.StatusOK, rec.Code, rec.Body.String())

	tok := e.deviceToken(d.DeviceCode)
	require.Equal(e.t, http.StatusOK, tok.Code, tok.Body.String())

	return decodeJSON[tokenResponse](e.t, tok)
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
