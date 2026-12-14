package hosted

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/proxy"
)

func (e *testEnv) assertion(accessToken string) proxyCall {
	e.t.Helper()

	rec := e.do(testRequest{method: http.MethodGet, target: "/test/proxy", headers: map[string]string{"Authorization": "Bearer " + accessToken}})
	require.Equal(e.t, http.StatusOK, rec.Code, rec.Body.String())

	return assertionClaims(e.t, decodeJSON[map[string]string](e.t, rec)["delegation"])
}

func TestConsentGrantsOnlyWhatThePersonCanGrant(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.addUser("alice")
	session := env.login("alice")
	clientID := env.register(testRedirectURI)

	p := newPKCE()
	id := env.consentID(authorizeParams(clientID, p, "offline_access panda:trigger panda"))

	view := decodeJSON[consentView](t, env.web(http.MethodGet, "/consent/"+id, session, nil))
	assert.Len(t, view.Access.Datasources, 2)
	assert.Equal(t, []string{proxy.FeatureEthNode, proxy.FeatureFaucet}, view.Access.Features)
	assert.Equal(t, Permissions{AllData: true, Datasources: []string{}, Workflows: []string{}, Features: []string{proxy.FeatureEthNode}}, view.Defaults)

	for _, perms := range []any{map[string]any{}, Permissions{Datasources: []string{"clickhouse/secret"}, Features: []string{proxy.FeatureUploads}}} {
		rec := env.web(http.MethodPost, "/consent/"+id, session, map[string]any{"decision": "allow", "permissions": perms})
		assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	}

	rec := env.web(http.MethodPost, "/consent/"+id, session, map[string]any{"decision": "allow", "permissions": Permissions{
		Datasources: []string{"clickhouse/secret", "clickhouse/xatu"},
		Workflows:   []string{"deploy", "release"},
		Features:    []string{proxy.FeatureUploads, proxy.FeatureFaucet},
	}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	loc := env.followCallback(decodeJSON[map[string]string](t, rec)["redirect_url"])
	token := env.exchangeCode(clientID, loc.Query().Get("code"), p)
	require.Equal(t, http.StatusOK, token.Code, token.Body.String())

	tokens := decodeJSON[tokenResponse](t, token)
	assert.ElementsMatch(t, []string{"offline_access", "panda"}, strings.Fields(tokens.Scope))

	want := Permissions{Datasources: []string{"clickhouse/xatu"}, Workflows: []string{"deploy"}, Features: []string{proxy.FeatureFaucet}}

	connections := decodeJSON[struct {
		Connections []connectionView `json:"connections"`
	}](t, env.web(http.MethodGet, "/connections", session, nil)).Connections
	require.Len(t, connections, 1)
	assert.Equal(t, want, connections[0].Permissions)

	claims := env.assertion(tokens.AccessToken)
	assert.Equal(t, clientID, claims.Client)
	assert.Equal(t, connections[0].ID, claims.Grant)
	assert.Equal(t, want, claims.Perm)

	for _, call := range env.proxy.recorded() {
		assert.Equal(t, "/access", call.Path)
		assert.Equal(t, accessClientID, call.Client)
		assert.Equal(t, Permissions{}, call.Perm)
	}

	refreshed := env.refresh(clientID, tokens.RefreshToken, url.Values{"scope": {"panda:trigger offline_access"}})
	require.Equal(t, http.StatusOK, refreshed.Code, refreshed.Body.String())
	assert.Equal(t, want, env.assertion(decodeJSON[tokenResponse](t, refreshed).AccessToken).Perm)

	meta := decodeJSON[map[string]any](t, env.do(testRequest{method: http.MethodGet, target: "/.well-known/oauth-protected-resource"}))
	assert.Equal(t, []any{"panda", "offline_access"}, meta["scopes_supported"])
}

func TestChangingPermissionsAppliesToTheNextCall(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.addUser("alice")
	session := env.login("alice")
	tokens := env.deviceTokens(session, allData)

	before := env.assertion(tokens.AccessToken)
	assert.Equal(t, Permissions{AllData: true}, before.Perm)

	narrowed := Permissions{Datasources: []string{"prometheus/metrics"}}

	rec := env.web(http.MethodPatch, "/connections/"+before.Grant, session, map[string]any{"permissions": narrowed})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, narrowed.normalized(), decodeJSON[connectionView](t, rec).Permissions)

	assert.Equal(t, narrowed, env.assertion(tokens.AccessToken).Perm)

	for _, perms := range []Permissions{{}, {Workflows: []string{"release"}}} {
		rec := env.web(http.MethodPatch, "/connections/"+before.Grant, session, map[string]any{"permissions": perms})
		assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	}

	assert.Equal(t, narrowed, env.assertion(tokens.AccessToken).Perm)

	access := decodeJSON[proxy.AccessResponse](t, env.web(http.MethodGet, "/access", session, nil))
	require.Len(t, access.Workflows, 1)
	assert.Equal(t, "deploy", access.Workflows[0].ID)
}

func TestPeopleActOnlyThroughTheirOwnConnections(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.addUser("alice")
	env.idp.addUser("bob")
	alice := env.login("alice")
	bob := env.login("bob")

	faucet := Permissions{Features: []string{proxy.FeatureFaucet}}
	grant := env.assertion(env.deviceTokens(alice, faucet).AccessToken).Grant

	signedOut := env.do(testRequest{method: http.MethodGet, target: "/test/person/" + grant})
	assert.Equal(t, http.StatusFound, signedOut.Code)
	assert.Equal(t, "/auth/login?return_to="+url.QueryEscape("/test/person/"+grant), signedOut.Header().Get("Location"))

	rec := env.do(testRequest{method: http.MethodGet, target: "/test/person/" + grant, cookies: []*http.Cookie{alice}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	claims := assertionClaims(t, decodeJSON[map[string]string](t, rec)["delegation"])
	assert.Equal(t, grant, claims.Grant)
	assert.Equal(t, faucet, claims.Perm)

	assert.Equal(t, http.StatusForbidden, env.do(testRequest{method: http.MethodGet, target: "/test/person/" + grant, cookies: []*http.Cookie{bob}}).Code)

	require.Equal(t, http.StatusNoContent, env.web(http.MethodDelete, "/connections/"+grant, alice, nil).Code)
	assert.Equal(t, http.StatusForbidden, env.do(testRequest{method: http.MethodGet, target: "/test/person/" + grant, cookies: []*http.Cookie{alice}}).Code)
}
