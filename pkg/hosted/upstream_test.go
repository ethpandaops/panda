package hosted

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/proxy"
)

func (e *testEnv) proxyBearer(accessToken string) (int, string) {
	e.t.Helper()

	rec := e.do(testRequest{method: http.MethodGet, target: "/test/proxy", headers: map[string]string{"Authorization": "Bearer " + accessToken}})
	if rec.Code != http.StatusOK {
		return rec.Code, ""
	}

	return rec.Code, strings.TrimPrefix(decodeJSON[map[string]string](e.t, rec)["authorization"], "Bearer ")
}

func (e *testEnv) personIntact(principal string) {
	e.t.Helper()

	assert.Zero(e.t, e.count(`SELECT epoch FROM hosted_users WHERE principal = $1`, principal))
	assert.Equal(e.t, 1, e.count(`SELECT COUNT(*) FROM hosted_users WHERE principal = $1 AND upstream_refresh_token IS NOT NULL`, principal))
	assert.Zero(e.t, e.count(`SELECT COUNT(*) FROM hosted_grants WHERE principal = $1 AND revoked_at IS NOT NULL`, principal))
}

func TestOpaqueUpstreamTokensKeepABearer(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t, func(c *Config) { c.UpstreamRefreshInterval = time.Nanosecond })
	env.idp.configure(func(f *fakeIdP) { f.opaqueAccess, f.refreshOmitsID = true, true })
	env.idp.addUser("alice")
	session := env.login("alice")
	tokens := env.deviceTokens(session, "read")

	code, bearer := env.proxyBearer(tokens.AccessToken)
	require.Equal(t, http.StatusOK, code)
	assert.True(t, isJWT(bearer), "the proxy bearer is the id token from sign-in, got %q", bearer)
	assert.Equal(t, "alice", jwtSubject(bearer))
	assert.GreaterOrEqual(t, env.idp.refreshes(), 1)

	env.exec(`UPDATE hosted_users SET upstream_bearer_expiry = now() - interval '1 second' WHERE principal = 'alice'`)

	unavailable := env.whoami(tokens.AccessToken)
	assert.Equal(t, http.StatusServiceUnavailable, unavailable.Code)
	assert.Contains(t, unavailable.Body.String(), "sign in to panda again")
	env.personIntact("alice")

	env.idp.configure(func(f *fakeIdP) { f.refreshOmitsID = false })

	code, bearer = env.proxyBearer(tokens.AccessToken)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "alice", jwtSubject(bearer))
}

func secondReplica(env *testEnv) *upstream {
	u := env.svc.upstream

	return &upstream{
		issuer: u.issuer, oauth: u.oauth, provider: u.provider, verifier: u.verifier,
		store: u.store, sealer: u.sealer, refreshInterval: u.refreshInterval, tokens: map[string]upstreamToken{},
	}
}

func TestConcurrentReplicaRefreshesDoNotRevoke(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.configure(func(f *fakeIdP) { f.rotateRefresh, f.refreshDelay = true, 200*time.Millisecond })
	env.idp.addUser("alice")
	session := env.login("alice")
	tokens := env.deviceTokens(session, "read")

	env.exec(`UPDATE hosted_users SET upstream_refreshed_at = now() - interval '1 hour' WHERE principal = 'alice'`)
	env.svc.upstream.forget("alice")

	replicas := []*upstream{env.svc.upstream, secondReplica(env)}
	results := make([]upstreamToken, len(replicas))
	errs := make([]error, len(replicas))

	var wg sync.WaitGroup

	for i, u := range replicas {
		wg.Go(func() { results[i], errs[i] = u.token(context.Background(), "alice") })
	}

	wg.Wait()

	for i := range replicas {
		require.NoError(t, errs[i])
		assert.NotEmpty(t, results[i].raw)
	}

	assert.Equal(t, 1, env.idp.refreshes(), "the second replica used the first one's refresh")
	env.personIntact("alice")
	assert.Equal(t, http.StatusOK, env.whoami(tokens.AccessToken).Code)
	assert.Equal(t, http.StatusOK, env.web(http.MethodGet, "/session", session, nil).Code)
}

func TestInvalidGrantForAReplacedRefreshTokenDoesNotRevoke(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t, func(c *Config) { c.UpstreamRefreshInterval = time.Nanosecond })
	env.idp.addUser("alice")
	session := env.login("alice")
	tokens := env.deviceTokens(session, "read")

	var once sync.Once

	env.idp.configure(func(f *fakeIdP) {
		f.refresh = map[string]string{}
		f.beforeRefreshFail = func() { once.Do(func() { env.login("alice") }) }
	})

	assert.NotEqual(t, http.StatusOK, env.whoami(tokens.AccessToken).Code)
	env.personIntact("alice")
	assert.Equal(t, http.StatusOK, env.whoami(tokens.AccessToken).Code)
}

func TestUserinfoAndIDTokensForPrincipalsWithColons(t *testing.T) {
	t.Parallel()

	const principal = "github:1001"

	env := newTestEnv(t)
	env.idp.addUser(principal)
	session := env.login(principal)

	device := env.deviceTokens(session, "read")

	userinfo := env.do(testRequest{method: http.MethodGet, target: "/userinfo", headers: map[string]string{"Authorization": "Bearer " + device.AccessToken}})
	require.Equal(t, http.StatusOK, userinfo.Code, userinfo.Body.String())
	assert.Equal(t, principal, decodeJSON[map[string]any](t, userinfo)["sub"])

	caller := decodeJSON[Caller](t, env.whoami(device.AccessToken))
	assert.Equal(t, principal, caller.Principal)

	clientID := env.register(testRedirectURI)
	code := env.codeTokens(session, clientID, "openid offline_access", "read")
	require.NotEmpty(t, code.IDToken)

	parts := strings.Split(code.IDToken, ".")
	require.Len(t, parts, 3)

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)

	var idClaims map[string]any
	require.NoError(t, json.Unmarshal(payload, &idClaims))
	assert.Equal(t, principal, idClaims["sub"])

	revoke := env.do(testRequest{method: http.MethodPost, target: "/revoke", form: url.Values{
		"client_id": {deviceClientID}, "token": {device.AccessToken}, "token_type_hint": {"access_token"},
	}})
	require.Equal(t, http.StatusOK, revoke.Code)
	assert.Equal(t, http.StatusUnauthorized, env.whoami(device.AccessToken).Code)
}

func TestConsentSummaryDelegatesOnlyWhatEachCallNeeds(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.addUser("alice")
	session := env.login("alice")
	d := env.startDevice()

	view := env.web(http.MethodGet, "/device/"+d.UserCode, session, nil)
	require.Equal(t, http.StatusOK, view.Code)

	got := decodeJSON[consentView](t, view)
	assert.Equal(t, []accessWorkflow{{ID: "deploy", Name: "Deploy"}}, got.Access.Workflows)
	assert.Len(t, got.Access.Datasources, 1)

	scopes := map[string]string{}

	for _, call := range env.proxy.recorded() {
		assert.Equal(t, summaryClientID, call.Client, call.Path)
		assert.Equal(t, summaryGrantID, call.Grant, call.Path)
		assert.Len(t, strings.Fields(call.Scope), 1, call.Path)
		scopes[call.Path] = call.Scope
	}

	assert.Equal(t, proxy.ScopeRead, scopes["/datasources"])
	assert.Equal(t, proxy.ScopeTrigger, scopes["/workflows"])
}
