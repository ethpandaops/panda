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

	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/proxy"
)

func TestAdminDrillsIntoPeopleAgentsAndTheirAuditTrail(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.idp.AddUser("root", adminGroup)
	env.idp.AddUser("alice")
	env.idp.AddUser("bob")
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

	type userPage struct {
		Users []adminUser
		Total int64
	}

	type connectionPage struct {
		Connections []adminConnection
		Total       int64
	}

	users := decodeJSON[userPage](t, env.web(http.MethodGet, "/admin/users", admin, nil)).Users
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
	idle := decodeJSON[userPage](t, env.web(http.MethodGet, "/admin/users", admin, nil)).Users
	for _, u := range idle {
		if u.Username == "bob" {
			assert.Equal(t, int64(0), u.Connections, "an idle-expired connection no longer authenticates, so it is not counted")
		}
	}

	byCalls := decodeJSON[userPage](t, env.web(http.MethodGet, "/admin/users?sort=calls_7d&order=asc&limit=2", admin, nil))
	assert.Equal(t, int64(3), byCalls.Total, "the total counts every match, not just the page")
	assert.Equal(t, []string{"root", "bob"}, []string{byCalls.Users[0].Username, byCalls.Users[1].Username})

	second := decodeJSON[userPage](t, env.web(http.MethodGet, "/admin/users?sort=calls_7d&order=asc&limit=2&offset=2", admin, nil))
	require.Len(t, second.Users, 1)
	assert.Equal(t, "alice", second.Users[0].Username)

	found := decodeJSON[userPage](t, env.web(http.MethodGet, "/admin/users?q=LIC", admin, nil))
	require.Len(t, found.Users, 1)
	assert.Equal(t, "alice", found.Users[0].Username)
	assert.Empty(t, decodeJSON[userPage](t, env.web(http.MethodGet, "/admin/users?q=%25", admin, nil)).Users, "% is matched literally, not as a wildcard")

	for _, bad := range []string{"sort=principal", "order=sideways", "limit=0", "limit=101", "offset=-1"} {
		assert.Equal(t, http.StatusBadRequest, env.web(http.MethodGet, "/admin/users?"+bad, admin, nil).Code, bad)
	}

	detail := decodeJSON[struct {
		User       adminUser
		Operations []operationUsage
	}](t, env.web(http.MethodGet, "/admin/users/"+url.PathEscape(alicePrincipal), admin, nil))
	assert.Equal(t, "alice", detail.User.Username)

	aliceConns := decodeJSON[connectionPage](t, env.web(http.MethodGet, "/admin/connections?principal="+url.QueryEscape(alicePrincipal), admin, nil))
	require.Len(t, aliceConns.Connections, 1)
	assert.Equal(t, "revoked_by_user", aliceConns.Connections[0].RevokedReason)
	assert.Equal(t, statusRevoked, aliceConns.Connections[0].Status)
	assert.Equal(t, narrowed.Normalized(), aliceConns.Connections[0].Permissions)

	expired := decodeJSON[connectionPage](t, env.web(http.MethodGet, "/admin/connections?status=expired", admin, nil))
	require.Len(t, expired.Connections, 1)
	assert.Equal(t, bobGrant, expired.Connections[0].ID)
	assert.Equal(t, []operationUsage{
		{Operation: "clickhouse.query", Calls: 2, Errors: 1, Users: 1, LastAt: detail.Operations[0].LastAt},
		{Operation: "prometheus.query", Calls: 1, Denied: 1, Users: 1, LastAt: detail.Operations[1].LastAt},
	}, detail.Operations)

	assert.Equal(t, http.StatusNotFound, env.web(http.MethodGet, "/admin/users/github:nobody", admin, nil).Code)

	product := aliceConns.Connections[0].Agent.Product
	agent := decodeJSON[struct{ Agent productUsage }](t, env.web(http.MethodGet, "/admin/agents/"+url.PathEscape(product), admin, nil))
	assert.Equal(t, int64(4), agent.Agent.Calls7d, "alice's and bob's device connections share a product")
	assert.Equal(t, int64(2), decodeJSON[connectionPage](t, env.web(http.MethodGet, "/admin/connections?product="+url.QueryEscape(product), admin, nil)).Total)
	assert.Equal(t, int64(1), decodeJSON[struct{ Total int64 }](t, env.web(http.MethodGet, "/admin/agents", admin, nil)).Total)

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

	const burst = 7

	env := newTestEnv(t, func(c *Config) { c.Limits = LimitsConfig{CallsPerMinute: 1, CallsBurst: burst} })
	env.idp.AddUser("alice")
	env.idp.AddUser("bob")
	alice := env.deviceTokens(env.login("alice"), allData).AccessToken
	bob := env.deviceTokens(env.login("bob"), allData).AccessToken

	for range burst {
		require.Equal(t, http.StatusOK, env.whoami(alice).Code)
	}

	limited := env.whoami(alice)
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
	assert.NotEmpty(t, limited.Header().Get("Retry-After"))
	assert.Equal(t, http.StatusOK, env.whoami(bob).Code, "one person's limit does not slow anyone else")
}

func TestGroupsRaiseTheirPeoplesLimits(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t, func(c *Config) {
		c.UpstreamRefreshInterval = time.Nanosecond
		c.Limits = LimitsConfig{CallsPerMinute: 1, CallsBurst: 2, Groups: map[string]GroupLimits{
			"core":   {CallsBurst: 5, MCPResultBytes: 300},
			"data":   {CallsBurst: 1, MCPResultBytes: 200, ResponseBytes: 400},
			"unused": {CallsBurst: 100, MCPResultBytes: 1_000, ResponseBytes: 1_000},
		}}
	})
	env.idp.AddUser("alice", "core", "data")
	env.idp.AddUser("bob", "visitors")
	alice := env.deviceTokens(env.login("alice"), allData).AccessToken
	bob := env.deviceTokens(env.login("bob"), allData).AccessToken

	allowed := func(token string) int {
		for calls := range 50 {
			if env.whoami(token).Code == http.StatusTooManyRequests {
				return calls
			}
		}

		return 50
	}

	assert.Equal(t, grant.Limits{MCPResultBytes: 300, ResponseBytes: 400}, decodeJSON[grant.Connection](t, env.whoami(alice)).Limits)
	assert.Equal(t, 4, allowed(alice), "the highest of a person's groups counts")
	assert.Equal(t, grant.Limits{}, decodeJSON[grant.Connection](t, env.whoami(bob)).Limits)
	assert.Equal(t, 1, allowed(bob))

	env.idp.AddUser("carol", "core")
	carol := env.deviceTokens(env.login("carol"), allData).AccessToken
	assert.Equal(t, grant.Limits{MCPResultBytes: 300}, decodeJSON[grant.Connection](t, env.whoami(carol)).Limits)

	env.idp.SetGroups("carol")
	assert.Equal(t, grant.Limits{}, decodeJSON[grant.Connection](t, env.whoami(carol)).Limits, "leaving a group ends its limits")
}
