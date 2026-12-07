package hosted

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/proxy"
)

func TestAdminDrillsIntoPeopleAgentsAndTheirAuditTrail(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.addUser("root", adminGroup)
	env.idp.addUser("alice")
	env.idp.addUser("bob")
	admin := env.login("root")
	alice := env.login("alice")
	bob := env.login("bob")

	alicePrincipal := decodeJSON[map[string]any](t, env.web(http.MethodGet, "/session", alice, nil))["principal"].(string)

	aliceTokens := env.deviceTokens(alice, allData)
	grant := env.assertion(aliceTokens.AccessToken).Grant
	env.use(aliceTokens.AccessToken, "clickhouse.query", "")
	env.use(aliceTokens.AccessToken, "clickhouse.query", "failed")
	env.use(aliceTokens.AccessToken, "prometheus.query", "denied")

	narrowed := Permissions{Datasources: []string{"prometheus/metrics"}}
	require.Equal(t, http.StatusOK, env.web(http.MethodPatch, "/connections/"+grant, alice, map[string]any{"permissions": narrowed}).Code)
	require.Equal(t, http.StatusNoContent, env.web(http.MethodDelete, "/connections/"+grant, alice, nil).Code)

	bobTokens := env.deviceTokens(bob, Permissions{Features: []string{proxy.FeatureFaucet}})
	env.use(bobTokens.AccessToken, "search", "")
	bobGrant := env.assertion(bobTokens.AccessToken).Grant

	assert.Equal(t, http.StatusForbidden, env.web(http.MethodGet, "/admin/events", alice, nil).Code)
	assert.Equal(t, http.StatusForbidden, env.web(http.MethodGet, "/admin/users", alice, nil).Code)

	users := decodeJSON[struct{ Users []adminUser }](t, env.web(http.MethodGet, "/admin/users", admin, nil)).Users
	byName := map[string]adminUser{}
	for _, u := range users {
		byName[u.Username] = u
	}

	assert.Equal(t, int64(3), byName["alice"].Calls7d)
	assert.Equal(t, int64(1), byName["alice"].Errors7d)
	assert.Equal(t, int64(1), byName["alice"].Denied7d)
	assert.Equal(t, int64(0), byName["alice"].Connections, "alice revoked her only connection")
	assert.Equal(t, int64(1), byName["bob"].Calls7d)
	assert.Equal(t, int64(1), byName["bob"].Connections)

	env.exec(`UPDATE hosted_grants SET created_at = $2, last_used_at = $2 WHERE id = $1`, bobGrant, time.Now().Add(-env.svc.cfg.IdleExpiry-time.Hour))
	idle := decodeJSON[struct{ Users []adminUser }](t, env.web(http.MethodGet, "/admin/users", admin, nil)).Users
	for _, u := range idle {
		if u.Username == "bob" {
			assert.Equal(t, int64(0), u.Connections, "an idle-expired connection no longer authenticates, so it is not counted")
		}
	}

	detail := decodeJSON[struct {
		User        adminUser
		Connections []adminConnection
		Operations  []operationUsage
	}](t, env.web(http.MethodGet, "/admin/users/"+url.PathEscape(alicePrincipal), admin, nil))
	assert.Equal(t, "alice", detail.User.Username)
	require.Len(t, detail.Connections, 1)
	assert.Equal(t, "revoked_by_user", detail.Connections[0].RevokedReason)
	assert.False(t, detail.Connections[0].Active)
	assert.Equal(t, narrowed.normalized(), detail.Connections[0].Permissions)
	assert.Equal(t, []operationUsage{
		{Operation: "clickhouse.query", Calls: 2, Errors: 1, Users: 1, LastAt: detail.Operations[0].LastAt},
		{Operation: "prometheus.query", Calls: 1, Denied: 1, Users: 1, LastAt: detail.Operations[1].LastAt},
	}, detail.Operations)

	assert.Equal(t, http.StatusNotFound, env.web(http.MethodGet, "/admin/users/github:nobody", admin, nil).Code)

	agent := decodeJSON[struct {
		Agent       productUsage
		Connections []adminConnection
	}](t, env.web(http.MethodGet, "/admin/agents/"+url.PathEscape(detail.Connections[0].Agent.Product), admin, nil))
	assert.Equal(t, int64(4), agent.Agent.Calls7d, "alice's and bob's device connections share a product")
	assert.Len(t, agent.Connections, 2)

	type page struct {
		Events     []auditEvent
		NextBefore *int64 `json:"next_before"`
	}

	trail := decodeJSON[page](t, env.web(http.MethodGet, "/admin/events?principal="+url.QueryEscape(alicePrincipal), admin, nil))
	kinds := make([]string, 0, len(trail.Events))
	for _, e := range trail.Events {
		kinds = append(kinds, e.Kind+"/"+e.Operation+"/"+e.Outcome)
	}

	assert.Equal(t, []string{
		"revoked//", "permissions_changed//", "call/prometheus.query/denied", "call/clickhouse.query/error", "call/clickhouse.query/ok", "connected//",
	}, kinds)
	assert.JSONEq(t, `{"reason":"revoked_by_user"}`, string(trail.Events[0].Detail))
	assert.Nil(t, trail.NextBefore)

	first := decodeJSON[page](t, env.web(http.MethodGet, "/admin/events?limit=4", admin, nil))
	require.Len(t, first.Events, 4)
	require.NotNil(t, first.NextBefore)

	rest := decodeJSON[page](t, env.web(http.MethodGet, "/admin/events?limit=4&before="+strconv.FormatInt(*first.NextBefore, 10), admin, nil))
	assert.Len(t, rest.Events, 4, "eight events in all: alice's six, and bob's connection and call")
	assert.Less(t, rest.Events[0].ID, first.Events[3].ID)

	denied := decodeJSON[page](t, env.web(http.MethodGet, "/admin/events?outcome=denied", admin, nil))
	require.Len(t, denied.Events, 1)
	assert.Equal(t, "prometheus.query", denied.Events[0].Operation)

	env.exec(`SELECT setval('hosted_events_id_seq', 3000000000)`)
	env.use(env.deviceTokens(bob, Permissions{Features: []string{proxy.FeatureFaucet}}).AccessToken, "search", "")
	beyondInt32 := decodeJSON[page](t, env.web(http.MethodGet, "/admin/events?limit=1&before=3000000100", admin, nil))
	require.Len(t, beyondInt32.Events, 1)
	assert.Equal(t, "call", beyondInt32.Events[0].Kind)
	assert.Greater(t, beyondInt32.Events[0].ID, int64(3000000000))
}

func TestAdminPathParamsDecodeOnce(t *testing.T) {
	t.Parallel()

	r := chi.NewRouter()
	r.Get("/agents/{product}", func(w http.ResponseWriter, r *http.Request) {
		v, ok := pathParam(r, "product")
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}

		_, _ = w.Write([]byte(v))
	})

	for target, want := range map[string]string{
		"/agents/Claude%20Code": "Claude Code",
		"/agents/github%3A1001": "github:1001",
		"/agents/a%2Fb":         "a/b",
		"/agents/100%2541":      "100%41",
		"/agents/plain":         "plain",
	} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		assert.Equal(t, want, rec.Body.String(), target)
	}
}

func TestAgentCallsAreLimitedPerPerson(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.addUser("alice")
	env.idp.addUser("bob")
	alice := env.deviceTokens(env.login("alice"), allData).AccessToken
	bob := env.deviceTokens(env.login("bob"), allData).AccessToken

	for range callsBurst {
		require.Equal(t, http.StatusOK, env.whoami(alice).Code)
	}

	limited := env.whoami(alice)
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
	assert.NotEmpty(t, limited.Header().Get("Retry-After"))
	assert.Equal(t, http.StatusOK, env.whoami(bob).Code, "one person's limit does not slow anyone else")
}
