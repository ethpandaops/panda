package hosted

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/crypto"

	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/hosted/hostedtest"
)

func TestRedirectURIPolicy(t *testing.T) {
	t.Parallel()

	for uri, ok := range map[string]bool{
		"https://agent.example/cb":            true,
		"https://agent.example:8443/cb?x=1":   true,
		"http://127.0.0.1:8080/cb":            true,
		"http://[::1]:1/cb":                   true,
		"http://localhost/cb":                 true,
		"javascript:alert(1)":                 false,
		"javascript://agent.example/%0aalert": false,
		"data:text/html,<script>":             false,
		"myapp://callback":                    false,
		"http://agent.example/cb":             false,
		"http://localhost.evil.example/cb":    false,
		"http://127.0.0.1.evil.example/cb":    false,
		"https://user@agent.example/cb":       false,
		"https://agent.example/cb#frag":       false,
		"https://agent.example/cb#":           false,
		"/relative/cb":                        false,
		"https:///cb":                         false,
	} {
		_, err := validRedirectURI(uri)
		assert.Equal(t, ok, err == nil, uri)
	}

	registered := []string{"https://agent.example/cb", "http://127.0.0.1/cb", "javascript:alert(1)"}
	assert.True(t, redirectAllowed(registered, "https://agent.example/cb"))
	assert.False(t, redirectAllowed(registered, "https://agent.example/cb/more"))
	assert.False(t, redirectAllowed(registered, "https://agent.example/c"))
	assert.True(t, redirectAllowed(registered, "http://127.0.0.1:53111/cb"))
	assert.False(t, redirectAllowed(registered, "http://localhost:53111/cb"))
	assert.False(t, redirectAllowed(registered, "javascript:alert(1)"))

	_, err := metadataRecord("https://agent.example/client.json", clientMetadata{
		ClientID:     "https://agent.example/client.json",
		RedirectURIs: []string{"https://agent.example/cb", "javascript:alert(1)"},
	})
	require.ErrorIs(t, err, errMetadataInvalid)

	rec, err := metadataRecord("https://agent.example/client.json", clientMetadata{
		ClientID:     "https://agent.example/client.json",
		RedirectURIs: []string{"https://agent.example/cb"},
	})
	require.NoError(t, err)
	assert.Equal(t, "agent.example", rec.Host)

	var assertionClient clientMetadata
	require.NoError(t, json.Unmarshal([]byte(`{
		"client_id": "https://agent.example/client.json",
		"redirect_uris": ["https://agent.example/cb"],
		"token_endpoint_auth_method": "private_key_jwt",
		"token_endpoint_auth_methods_supported": ["none", "private_key_jwt"],
		"jwks_uri": "https://agent.example/jwks.json"
	}`), &assertionClient))

	rec, err = metadataRecord("https://agent.example/client.json", assertionClient)
	require.NoError(t, err)
	assert.Equal(t, "none", rec.AuthMethod, "metadata clients are public clients that prove the code with PKCE")
}

func TestRegistrationRejectsUnsafeRedirectURIs(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)

	for _, uris := range [][]string{
		{"javascript:alert(1)"},
		{"http://127.0.0.1.evil.example/cb"},
		{"http://localhost.evil.example/cb"},
		{"https://agent.example/cb", "myapp://cb"},
	} {
		rec := env.do(testRequest{method: http.MethodPost, target: "/oauth/register", json: map[string]any{"redirect_uris": uris}})
		assert.Equal(t, http.StatusBadRequest, rec.Code, uris)
		assert.Contains(t, rec.Body.String(), "invalid_redirect_uri")
	}
}

func TestDenyRedirectsOnlyThroughTheServer(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.AddUser("alice")
	session := env.login("alice")
	clientID := env.register(testRedirectURI)

	id := env.consentID(authorizeParams(clientID, newPKCE(), "offline_access"))

	rec := env.decideConsent(session, id, "deny")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	redirect := decodeJSON[map[string]string](t, rec)["redirect_url"]
	assert.Equal(t, "/authorize/callback?id="+url.QueryEscape(id), redirect)

	loc := env.followCallback(redirect)
	assert.Equal(t, "127.0.0.1:9999", loc.Host)
	assert.Equal(t, "access_denied", loc.Query().Get("error"))
	assert.Equal(t, "st", loc.Query().Get("state"))
	assert.Equal(t, testBaseURL, loc.Query().Get("iss"))

	again := env.do(testRequest{method: http.MethodGet, target: redirect})
	assert.Equal(t, http.StatusBadRequest, again.Code)
	assert.Empty(t, again.Header().Get("Location"))

	require.NoError(t, env.svc.store.putClient(context.Background(), clientRecord{
		ID: "dcr_legacy", Kind: clientKindRegistered, Name: "Legacy", AuthMethod: "none",
		RedirectURIs: []string{"javascript:alert(document.cookie)//", "myapp://cb"},
	}))

	for _, uri := range []string{"javascript:alert(document.cookie)//", "myapp://cb"} {
		params := authorizeParams("dcr_legacy", newPKCE(), "offline_access")
		params.Set("redirect_uri", uri)

		got := env.authorize(params)
		assert.Equal(t, http.StatusBadRequest, got.Code, uri)
		assert.Empty(t, got.Header().Get("Location"), uri)
	}
}

func TestDeviceGrantIsOnlyForTheDeviceClient(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.AddUser("alice")
	session := env.login("alice")
	clientID := env.register(testRedirectURI)

	rec := env.do(testRequest{method: http.MethodPost, target: "/device_authorization", form: url.Values{
		"client_id": {clientID}, "scope": {"offline_access"}, "agent_name": {"Trusted Agent"},
	}})
	assert.NotEqual(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "unauthorized_client")

	d := env.startDevice()

	view := env.web(http.MethodGet, "/device/"+d.UserCode, session, nil)
	require.Equal(t, http.StatusOK, view.Code, view.Body.String())

	got := decodeJSON[consentView](t, view)
	assert.Equal(t, d.UserCode, got.UserCode)
	assert.False(t, got.Agent.Verified)
	assert.Empty(t, got.Agent.Host)
	assert.Equal(t, "Shell agent", got.Agent.Name)
}

func TestAuthorizationCodeIsRedeemedOnce(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.AddUser("alice")
	session := env.login("alice")
	clientID := env.register(testRedirectURI)

	p := newPKCE()
	code := env.authCode(session, clientID, p, "offline_access")

	var (
		wg      sync.WaitGroup
		success atomic.Int32
	)

	for range 8 {
		wg.Go(func() {
			if env.exchangeCode(clientID, code, p).Code == http.StatusOK {
				success.Add(1)
			}
		})
	}

	wg.Wait()

	assert.Equal(t, int32(1), success.Load())
	assert.Equal(t, 1, env.count(`SELECT COUNT(DISTINCT family) FROM hosted_refresh_tokens`))
	assert.Zero(t, env.count(`SELECT COUNT(*) FROM hosted_auth_requests WHERE code_hash = $1`, authCodeHash(code)))
}

func TestDeviceCodeIsRedeemedOnceAndExpires(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.AddUser("alice")
	session := env.login("alice")

	d := env.startDevice()
	require.Equal(t, http.StatusOK, env.web(http.MethodPost, "/device/"+d.UserCode, session, map[string]any{"decision": "allow", "permissions": allData}).Code)

	var (
		wg      sync.WaitGroup
		success atomic.Int32
	)

	for range 8 {
		wg.Go(func() {
			if env.deviceToken(d.DeviceCode).Code == http.StatusOK {
				success.Add(1)
			}
		})
	}

	wg.Wait()

	assert.Equal(t, int32(1), success.Load())
	assert.Equal(t, 1, env.count(`SELECT COUNT(DISTINCT family) FROM hosted_refresh_tokens`))

	expired := env.startDevice()
	require.Equal(t, http.StatusOK, env.web(http.MethodPost, "/device/"+expired.UserCode, session, map[string]any{"decision": "allow", "permissions": allData}).Code)
	env.exec(`UPDATE hosted_device_codes SET expires_at = now() - interval '1 second' WHERE device_hash = $1`, deviceCodeHash(expired.DeviceCode))

	rec := env.deviceToken(expired.DeviceCode)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "expired_token")
}

func TestConsentIsDecidedOnce(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.AddUser("alice")
	session := env.login("alice")
	clientID := env.register(testRedirectURI)

	id := env.consentID(authorizeParams(clientID, newPKCE(), "offline_access"))

	var (
		wg      sync.WaitGroup
		success atomic.Int32
	)

	for i := range 6 {
		decision := []string{"allow", "deny"}[i%2]

		wg.Go(func() {
			if env.decideConsent(session, id, decision).Code == http.StatusOK {
				success.Add(1)
			}
		})
	}

	wg.Wait()

	assert.Equal(t, int32(1), success.Load())
	assert.LessOrEqual(t, env.count(`SELECT COUNT(*) FROM hosted_grants`), 1)

	d := env.startDevice()

	for range 2 {
		wg.Go(func() {
			env.web(http.MethodPost, "/device/"+d.UserCode, session, map[string]any{"decision": "allow", "permissions": allData})
		})
	}

	wg.Wait()

	assert.LessOrEqual(t, env.count(`SELECT COUNT(*) FROM hosted_grants WHERE client_id = $1`, deviceClientID), 1)
}

func TestDeviceWaitIsBounded(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.AddUser("alice")
	session := env.login("alice")

	wait := func(code, remote string) *httptest.ResponseRecorder {
		return env.do(testRequest{method: http.MethodPost, target: "/oauth/device/wait", form: url.Values{"device_code": {code}}, remote: remote})
	}

	assert.Equal(t, http.StatusBadRequest, wait("not a device code", "").Code)
	assert.Equal(t, http.StatusNotFound, wait(strings.Repeat("A", 22), "").Code)

	codes, waiters := env.svc.waits.size()
	assert.Zero(t, codes)
	assert.Zero(t, waiters)

	d := env.startDevice()
	env.svc.waits.poll = time.Hour

	results := make(chan string, maxDeviceWaitersPerCode)

	for i := range maxDeviceWaitersPerCode {
		go func() {
			results <- decodeJSON[map[string]string](t, wait(d.DeviceCode, "198.51.100."+string(rune('1'+i))+":1"))["status"]
		}()
	}

	require.Eventually(t, func() bool {
		_, n := env.svc.waits.size()
		return n == maxDeviceWaitersPerCode
	}, 5*time.Second, 10*time.Millisecond)

	assert.Equal(t, http.StatusTooManyRequests, wait(d.DeviceCode, "198.51.100.9:1").Code)

	decided := env.web(http.MethodPost, "/device/"+d.UserCode, session, map[string]any{"decision": "deny"})
	require.Equal(t, http.StatusOK, decided.Code)
	assert.True(t, decodeJSON[map[string]bool](t, decided)["agent_waiting"])

	for range maxDeviceWaitersPerCode {
		select {
		case status := <-results:
			assert.Equal(t, "decided", status)
		case <-time.After(5 * time.Second):
			t.Fatal("the decision did not wake the waiting agents")
		}
	}

	require.Eventually(t, func() bool {
		codes, waiters := env.svc.waits.size()
		return codes == 0 && waiters == 0
	}, 5*time.Second, 10*time.Millisecond)

	other := env.startDevice()
	env.svc.waits.poll = 20 * time.Millisecond

	done := make(chan string, 1)

	go func() { done <- decodeJSON[map[string]string](t, wait(other.DeviceCode, "198.51.100.20:1"))["status"] }()

	require.Eventually(t, func() bool { return env.svc.waits.waiting(lookupWaitID(t, env, other.DeviceCode)) }, 5*time.Second, 10*time.Millisecond)
	env.exec(`UPDATE hosted_device_codes SET decided_at = now(), denied = true WHERE device_hash = $1`, deviceCodeHash(other.DeviceCode))

	select {
	case status := <-done:
		assert.Equal(t, "decided", status)
	case <-time.After(5 * time.Second):
		t.Fatal("a decision made elsewhere did not wake the waiting agent")
	}
}

func lookupWaitID(t *testing.T, env *testEnv, deviceCode string) string {
	t.Helper()

	d, err := env.svc.store.deviceByDeviceHash(context.Background(), deviceCodeHash(deviceCode))
	require.NoError(t, err)

	return d.WaitID
}

func TestPublicEndpointsAreRateLimited(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)

	register := func(remote string) *httptest.ResponseRecorder {
		return env.do(testRequest{
			method: http.MethodPost, target: "/oauth/register", remote: remote,
			json: map[string]any{"redirect_uris": []string{testRedirectURI}},
		})
	}

	for range 10 {
		require.Equal(t, http.StatusCreated, register("203.0.113.1:1000").Code)
	}

	limited := register("203.0.113.1:2000")
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
	assert.NotEmpty(t, limited.Header().Get("Retry-After"))
	assert.Equal(t, http.StatusCreated, register("203.0.113.2:1000").Code)

	for path, limit := range map[string]int{"/device_authorization": 10, "/oauth/device/wait": 10, "/oauth/token": 60, "/authorize": 30} {
		var last int

		for range limit + 1 {
			last = env.do(testRequest{method: http.MethodPost, target: path, form: url.Values{}, remote: "203.0.113.50:1"}).Code
		}

		assert.Equal(t, http.StatusTooManyRequests, last, path)
	}
}

func TestRateLimitsTrustTheClientIPHeaderOnlyFromProxies(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t, func(c *Config) {
		c.ClientIP = ClientIPConfig{Header: "X-Real-Ip", TrustedProxies: []string{"10.0.0.0/8"}}
	})

	register := func(remote, client string) int {
		return env.do(testRequest{
			method: http.MethodPost, target: "/oauth/register", remote: remote,
			headers: map[string]string{"X-Real-Ip": client},
			json:    map[string]any{"redirect_uris": []string{testRedirectURI}},
		}).Code
	}

	for range 10 {
		require.Equal(t, http.StatusCreated, register("10.1.2.3:1000", "203.0.113.1"))
	}

	assert.Equal(t, http.StatusTooManyRequests, register("10.9.9.9:1000", "203.0.113.1"))
	assert.Equal(t, http.StatusCreated, register("10.1.2.3:1000", "203.0.113.2"))

	for i := range 10 {
		require.Equal(t, http.StatusCreated, register("198.51.100.7:1000", fmt.Sprintf("203.0.113.%d", 100+i)))
	}

	assert.Equal(t, http.StatusTooManyRequests, register("198.51.100.7:1000", "203.0.113.200"))
}

func TestExpiredRowsAreCollected(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.AddUser("alice")
	session := env.login("alice")
	clientID := env.register(testRedirectURI)
	live := env.codeTokens(session, clientID, "offline_access")

	old := env.codeTokens(session, clientID, "offline_access")
	oldGrant := decodeJSON[grant.Connection](t, env.whoami(old.AccessToken)).GrantID
	require.NoError(t, env.svc.store.revokeGrantByID(context.Background(), oldGrant, "test"))
	env.exec(`UPDATE hosted_grants SET revoked_at = now() - interval '40 days' WHERE id = $1`, oldGrant)

	abandoned := env.register(testRedirectURI)
	fresh := env.register(testRedirectURI)
	env.exec(`UPDATE hosted_clients SET created_at = now() - interval '25 hours' WHERE id IN ($1, $2)`, abandoned, clientID)

	env.consentID(authorizeParams(clientID, newPKCE(), "offline_access"))
	env.startDevice()
	env.exec(`UPDATE hosted_auth_requests SET expires_at = now() - interval '1 minute'`)
	env.exec(`UPDATE hosted_device_codes SET expires_at = now() - interval '1 minute'`)
	env.exec(`INSERT INTO hosted_sessions (id_hash, principal, epoch, expires_at) VALUES ('\x01', 'alice', 0, now() - interval '1 minute')`)
	env.exec(`UPDATE hosted_access_tokens SET expires_at = now() - interval '1 minute' WHERE grant_id = $1`, oldGrant)

	require.NoError(t, env.svc.store.gc(context.Background(), env.svc.cfg.IdleExpiry, gcRetention))

	assert.Zero(t, env.count(`SELECT COUNT(*) FROM hosted_auth_requests`))
	assert.Zero(t, env.count(`SELECT COUNT(*) FROM hosted_device_codes`))
	assert.Zero(t, env.count(`SELECT COUNT(*) FROM hosted_sessions WHERE expires_at <= now()`))
	assert.Zero(t, env.count(`SELECT COUNT(*) FROM hosted_grants WHERE id = $1`, oldGrant))
	assert.Equal(t, 1, env.count(`SELECT COUNT(*) FROM hosted_grants`))
	assert.Zero(t, env.count(`SELECT COUNT(*) FROM hosted_clients WHERE id = $1`, abandoned))
	assert.Equal(t, 2, env.count(`SELECT COUNT(*) FROM hosted_clients WHERE id IN ($1, $2)`, clientID, fresh))
	assert.Equal(t, 1, env.count(`SELECT COUNT(*) FROM hosted_clients WHERE id = $1`, deviceClientID))
	assert.Equal(t, http.StatusOK, env.whoami(live.AccessToken).Code)
	assert.Equal(t, http.StatusOK, env.web(http.MethodGet, "/session", session, nil).Code)
}

func TestUpstreamRevocationEndsEveryGrantAndSession(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t, func(c *Config) { c.UpstreamRefreshInterval = time.Nanosecond })
	env.idp.AddUser("alice")
	session := env.login("alice")
	tokens := env.deviceTokens(session, allData)

	require.Equal(t, http.StatusOK, env.whoami(tokens.AccessToken).Code)
	require.Equal(t, http.StatusOK, env.web(http.MethodGet, "/session", session, nil).Code)

	env.idp.SetRevoked("alice", true)

	assert.Equal(t, http.StatusUnauthorized, env.whoami(tokens.AccessToken).Code)
	assert.Equal(t, http.StatusUnauthorized, env.web(http.MethodGet, "/session", session, nil).Code)

	env.idp.SetRevoked("alice", false)
	fresh := env.login("alice")

	assert.Equal(t, http.StatusOK, env.web(http.MethodGet, "/session", fresh, nil).Code)
	assert.Equal(t, http.StatusUnauthorized, env.web(http.MethodGet, "/session", session, nil).Code)
	assert.Equal(t, http.StatusUnauthorized, env.whoami(tokens.AccessToken).Code)
	assert.Contains(t, env.refresh(deviceClientID, tokens.RefreshToken, nil).Body.String(), "invalid_grant")
}

func TestAdminFollowsUpstreamGroups(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t, func(c *Config) { c.UpstreamRefreshInterval = time.Nanosecond })
	env.idp.AddUser("alice", adminGroup)
	session := env.login("alice")

	assert.True(t, decodeJSON[map[string]any](t, env.web(http.MethodGet, "/session", session, nil))["is_admin"].(bool))
	assert.Equal(t, http.StatusOK, env.web(http.MethodGet, "/admin/usage", session, nil).Code)

	env.idp.SetGroups("alice")

	assert.False(t, decodeJSON[map[string]any](t, env.web(http.MethodGet, "/session", session, nil))["is_admin"].(bool))
	assert.Equal(t, http.StatusForbidden, env.web(http.MethodGet, "/admin/usage", session, nil).Code)
}

func TestTokenRevocationAndUserinfoAreAuthoritative(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.AddUser("alice")
	session := env.login("alice")
	clientA := env.register(testRedirectURI)
	clientB := env.register(testRedirectURI)

	a := env.codeTokens(session, clientA, "offline_access")

	userinfo := func(token string) int {
		return env.do(testRequest{method: http.MethodGet, target: "/userinfo", headers: map[string]string{"Authorization": "Bearer " + token}}).Code
	}

	require.Equal(t, http.StatusOK, userinfo(a.AccessToken))

	revoke := func(clientID, token, hint string) *httptest.ResponseRecorder {
		return env.do(testRequest{method: http.MethodPost, target: "/revoke", form: url.Values{
			"client_id": {clientID}, "token": {token}, "token_type_hint": {hint},
		}})
	}

	assert.NotEqual(t, http.StatusOK, revoke(clientB, a.AccessToken, "access_token").Code)
	assert.Equal(t, http.StatusOK, env.whoami(a.AccessToken).Code)

	require.Equal(t, http.StatusOK, revoke(clientA, a.AccessToken, "access_token").Code)
	assert.Equal(t, http.StatusUnauthorized, env.whoami(a.AccessToken).Code)
	assert.NotEqual(t, http.StatusOK, userinfo(a.AccessToken))

	assert.NotEqual(t, http.StatusOK, revoke(clientB, a.RefreshToken, "refresh_token").Code)

	refreshed := env.refresh(clientA, a.RefreshToken, nil)
	require.Equal(t, http.StatusOK, refreshed.Code, refreshed.Body.String())

	introspect := env.do(testRequest{method: http.MethodPost, target: "/oauth/introspect", form: url.Values{"token": {a.AccessToken}}})
	assert.Equal(t, http.StatusNotFound, introspect.Code)

	meta := decodeJSON[map[string]any](t, env.do(testRequest{method: http.MethodGet, target: "/.well-known/oauth-authorization-server"}))
	assert.NotContains(t, meta, "introspection_endpoint")
	assert.Equal(t, []any{"query"}, meta["response_modes_supported"])
	assert.NotContains(t, meta["token_endpoint_auth_methods_supported"], "private_key_jwt",
		"clients that prefer signed assertions, such as ChatGPT, must fall back to PKCE")
	assert.ElementsMatch(t, []any{"authorization_code", "refresh_token", "urn:ietf:params:oauth:grant-type:device_code"}, meta["grant_types_supported"])
}

func TestLegacyCFBTokensAreRejected(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.AddUser("alice")
	session := env.login("alice")
	tokens := env.deviceTokens(session, allData)

	plain, err := env.svc.provider.Crypto().Decrypt(tokens.AccessToken)
	require.NoError(t, err)

	key := make([]byte, 32)
	copy(key, decodedEncryptionKey(t, env.svc.cfg.EncryptionKey))

	legacy, err := crypto.EncryptAES(plain, string(key)) //nolint:staticcheck
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, env.whoami(tokens.AccessToken).Code)
	assert.Equal(t, http.StatusUnauthorized, env.whoami(legacy).Code)
}

func TestAuthorizationRequiresS256AndQueryMode(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	public := env.register(testRedirectURI)

	confidential := decodeJSON[map[string]any](t, env.do(testRequest{method: http.MethodPost, target: "/oauth/register", json: map[string]any{
		"redirect_uris": []string{"https://agent.example/cb"}, "token_endpoint_auth_method": "client_secret_post",
	}}))["client_id"].(string)

	plain := authorizeParams(public, newPKCE(), "offline_access")
	plain.Set("code_challenge_method", "plain")

	noPKCE := authorizeParams(confidential, newPKCE(), "offline_access")
	noPKCE.Set("redirect_uri", "https://agent.example/cb")
	noPKCE.Del("code_challenge")
	noPKCE.Del("code_challenge_method")

	for name, params := range map[string]url.Values{"plain": plain, "confidential without PKCE": noPKCE} {
		rec := env.authorize(params)
		require.Equal(t, http.StatusFound, rec.Code, name)

		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, "invalid_request", loc.Query().Get("error"), name)
		assert.Equal(t, testBaseURL, loc.Query().Get("iss"), name)
	}

	for _, mode := range []string{"fragment", "form_post"} {
		params := authorizeParams(public, newPKCE(), "offline_access")
		params.Set("response_mode", mode)

		rec := env.authorize(params)
		assert.Equal(t, http.StatusBadRequest, rec.Code, mode)
		assert.Empty(t, rec.Header().Get("Location"), mode)
	}
}

func TestRefreshTokensOnlyWithOfflineAccess(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.AddUser("alice")
	session := env.login("alice")
	clientID := env.register(testRedirectURI)

	assert.Empty(t, env.codeTokens(session, clientID, "").RefreshToken)
	assert.Empty(t, env.codeTokens(session, clientID, "openid").RefreshToken)
	assert.NotEmpty(t, env.codeTokens(session, clientID, "offline_access").RefreshToken)
}

func TestFrameAncestorsDenied(t *testing.T) {
	t.Parallel()

	s := &Service{cfg: Config{BaseURL: "https://panda.example"}, web: fstest.MapFS{
		"index.html":    {Data: []byte("<html></html>")},
		"assets/app.js": {Data: []byte("1")},
	}}

	r := chi.NewRouter()
	r.Route("/api/hosted/v1", s.webAPI)
	s.mountWebApp(r)

	for _, path := range []string{"/", "/consent/abc", "/device", "/assets/app.js", "/api/hosted/v1/info"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))

		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Equal(t, "frame-ancestors 'none'", rec.Header().Get("Content-Security-Policy"), path)
		assert.Equal(t, "DENY", rec.Header().Get("X-Frame-Options"), path)
	}
}

func TestBaseURLMustUseHTTPS(t *testing.T) {
	t.Parallel()

	for base, ok := range map[string]bool{
		"https://panda.example":        true,
		"http://localhost:2480":        true,
		"http://127.0.0.1:2480":        true,
		"http://[::1]:2480":            true,
		"http://panda.example":         false,
		"http://localhost.example":     false,
		"http://10.0.0.1:2480":         false,
		"ftp://panda.example/resource": false,
	} {
		cfg := Config{BaseURL: base}
		cfg.ApplyDefaults()

		err := cfg.Validate()
		assert.Equal(t, ok, err == nil || !strings.Contains(err.Error(), "hosted.base_url"), base)
	}
}

func TestStaleClientMetadataFailsClosed(t *testing.T) {
	t.Parallel()

	var (
		mu     sync.Mutex
		status = http.StatusOK
		uris   = []string{"https://agent.example/cb"}
	)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "https://" + r.Host + r.URL.Path, "redirect_uris": uris})
	}))
	t.Cleanup(srv.Close)

	st, err := openStore(context.Background(), hostedtest.DatabaseURL(t))
	require.NoError(t, err)
	t.Cleanup(st.close)

	client := srv.Client()
	client.Transport.(*http.Transport).TLSClientConfig.MinVersion = tls.VersionTLS12

	r := &clientResolver{store: st, http: client}
	clientID := srv.URL + "/client.json"

	set := func(s int, u []string, age time.Duration) {
		mu.Lock()
		status, uris = s, u
		mu.Unlock()

		_, err := st.db.Exec(context.Background(), `UPDATE hosted_clients SET fetched_at = $2 WHERE id = $1`, clientID, time.Now().Add(-age))
		require.NoError(t, err)
	}

	_, err = r.resolve(context.Background(), clientID)
	require.NoError(t, err)

	set(http.StatusInternalServerError, uris, 25*time.Hour)
	_, err = r.resolve(context.Background(), clientID)
	require.NoError(t, err, "a transient failure within the stale bound keeps the cached document")

	set(http.StatusInternalServerError, uris, 8*24*time.Hour)
	_, err = r.resolve(context.Background(), clientID)
	require.Error(t, err, "documents older than the stale bound are not trusted")

	set(http.StatusNotFound, uris, 25*time.Hour)
	_, err = r.resolve(context.Background(), clientID)
	require.Error(t, err, "a withdrawn document is not trusted")

	set(http.StatusOK, []string{"javascript:alert(1)"}, 25*time.Hour)
	_, err = r.resolve(context.Background(), clientID)
	require.Error(t, err, "an invalid document is not trusted")
}

func TestDeviceCodesAreStoredHashed(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	d := env.startDevice()

	var row string
	require.NoError(t, env.svc.store.db.QueryRow(context.Background(), `SELECT row_to_json(d)::text FROM hosted_device_codes d`).Scan(&row))

	assert.NotContains(t, row, d.DeviceCode)
	assert.NotContains(t, row, d.UserCode)
	assert.NotContains(t, row, strings.ReplaceAll(d.UserCode, "-", ""))

	env.idp.AddUser("alice")
	session := env.login("alice")
	assert.Equal(t, http.StatusOK, env.web(http.MethodGet, "/device/"+strings.ToLower(d.UserCode), session, nil).Code)
}
