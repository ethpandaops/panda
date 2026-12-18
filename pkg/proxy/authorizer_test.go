package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/proxy/handlers"
	"github.com/ethpandaops/panda/pkg/types"
)

func testConfig() ServerConfig {
	cfg := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeNone},
		ClickHouse: []ClickHouseClusterConfig{
			{BaseDatasourceConfig: BaseDatasourceConfig{Name: "restricted", AllowedOrgs: []string{"ethpandaops"}}, Host: "example.com", Port: 8123, Username: "u", Password: "p"},
			{BaseDatasourceConfig: BaseDatasourceConfig{Name: "public", AllowedOrgs: []string{AllowAllAuthenticated}}, Host: "example.com", Port: 8123, Username: "u", Password: "p"},
			{BaseDatasourceConfig: BaseDatasourceConfig{Name: "unset"}, Host: "example.com", Port: 8123, Username: "u", Password: "p"},
		},
		Prometheus: []PrometheusInstanceConfig{
			{BaseDatasourceConfig: BaseDatasourceConfig{Name: "internal", AllowedOrgs: []string{"ethpandaops", "sigp"}}, URL: "https://prom.example.com"},
		},
	}
	cfg.ApplyDefaults()

	return cfg
}

func newTestAuthorizer(t *testing.T, log logrus.FieldLogger, cfg ServerConfig) *Authorizer {
	t.Helper()

	a, err := NewAuthorizer(log, cfg)
	require.NoError(t, err)

	return a
}

func requestWithProxyUser(method, path string, groups []string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	ctx := withAuthUser(req.Context(), &AuthUser{
		Subject:  "user1",
		Username: "testuser",
		Groups:   groups,
	})

	return req.WithContext(ctx)
}

// requestWithOAuthUser simulates an OAuth-authenticated user.
// In the real OAuth flow, Groups is populated from Orgs (see auth_simple.go line 339),
// so both auth paths are exercised via the proxy AuthUser context.
func requestWithOAuthUser(method, path string, orgs []string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	ctx := withAuthUser(req.Context(), &AuthUser{
		Subject:  "user1",
		Username: "testuser",
		Groups:   orgs,
	})

	return req.WithContext(ctx)
}

func TestAuthorizerMiddlewareAllowsMatchingOrg(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	srv, err := newServer(logrus.New(), cfg, "http://proxy.test", "18081")
	require.NoError(t, err)

	// User in ethpandaops org accessing restricted clickhouse.
	rec := httptest.NewRecorder()
	req := requestWithProxyUser(http.MethodPost, "/clickhouse", []string{"ethpandaops"})
	req.Header.Set("X-Datasource", "restricted")
	srv.mux.ServeHTTP(rec, req)

	// Should reach the handler (400 = missing query, not 403).
	assert.NotEqual(t, http.StatusForbidden, rec.Code, "should not be forbidden")
}

func TestAuthorizerMiddlewareDeniesNonMatchingOrg(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	srv, err := newServer(logrus.New(), cfg, "http://proxy.test", "18081")
	require.NoError(t, err)

	// User in wrong org accessing restricted clickhouse.
	rec := httptest.NewRecorder()
	req := requestWithProxyUser(http.MethodPost, "/clickhouse", []string{"other-org"})
	req.Header.Set("X-Datasource", "restricted")
	srv.mux.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestAuthorizerMiddlewareWildcardAllowsAnyAuthenticatedUser(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	srv, err := newServer(logrus.New(), cfg, "http://proxy.test", "18081")
	require.NoError(t, err)

	// "*" admits identities that carry no org group at all (CI accounts,
	// Dex tokens with only org:team groups).
	for _, groups := range [][]string{{"panda-ci"}, {"ethpandaops:Core"}, nil} {
		rec := httptest.NewRecorder()
		req := requestWithProxyUser(http.MethodPost, "/clickhouse", groups)
		req.Header.Set("X-Datasource", "public")
		srv.mux.ServeHTTP(rec, req)

		assert.NotEqual(t, http.StatusForbidden, rec.Code, "groups %v should reach a \"*\" datasource", groups)
	}
}

func TestAuthorizerMiddlewareDefaultDeny(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	srv, err := newServer(logrus.New(), cfg, "http://proxy.test", "18081")
	require.NoError(t, err)

	for _, tt := range []struct {
		name       string
		datasource string
	}{
		{name: "datasource without allowed_orgs", datasource: "unset"},
		{name: "unknown datasource name", datasource: "does-not-exist"},
		{name: "missing datasource header", datasource: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := requestWithProxyUser(http.MethodPost, "/clickhouse", []string{"ethpandaops"})
			if tt.datasource != "" {
				req.Header.Set("X-Datasource", tt.datasource)
			}
			srv.mux.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusForbidden, rec.Code)
		})
	}

	// An authenticated identity without groups (CI accounts, some Dex tokens)
	// must not be mistaken for auth mode "none".
	for _, groups := range [][]string{nil, {}} {
		for _, datasource := range []string{"restricted", "unset"} {
			rec := httptest.NewRecorder()
			req := requestWithProxyUser(http.MethodPost, "/clickhouse", groups)
			req.Header.Set("X-Datasource", datasource)
			srv.mux.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusForbidden, rec.Code, "groups %#v on %s", groups, datasource)
		}
	}
}

func TestAuthorizerDeniesMissingUserWhenAuthRequired(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	cfg.Auth.Mode = AuthModeOIDC

	a := newTestAuthorizer(t, logrus.New(), cfg)
	ctx := context.Background() // no user in context

	for _, tt := range []struct{ dsType, dsName string }{
		{"clickhouse", "public"},
		{"clickhouse", "unset"},
		{"ethnode", ""},
		{"datasources", ""},
		{"embed", ""},
		{"unknown", ""},
	} {
		assert.False(t, a.isAllowed(ctx, tt.dsType, tt.dsName), "%s/%s without a user", tt.dsType, tt.dsName)
	}

	resp := a.FilterDatasources(ctx, DatasourcesResponse{
		ClickHouseInfo:   []types.DatasourceInfo{{Name: "public"}},
		EthNodeAvailable: true,
	})
	assert.Empty(t, resp.ClickHouseInfo)
	assert.False(t, resp.EthNodeAvailable)
}

func TestAuthorizerMiddlewareAllowsNoAuthUser(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	srv, err := newServer(logrus.New(), cfg, "http://proxy.test", "18081")
	require.NoError(t, err)

	// No auth user (none mode) — allowed_orgs is not enforced, so even
	// datasources without allowed_orgs and unknown names pass through to the
	// handler (which 404s the unknown one).
	for _, datasource := range []string{"restricted", "unset", "does-not-exist"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/clickhouse", nil)
		req.Header.Set("X-Datasource", datasource)
		srv.mux.ServeHTTP(rec, req)

		assert.NotEqual(t, http.StatusForbidden, rec.Code, "no auth user should pass through for %q", datasource)
	}
}

func TestAuthorizerMiddlewareOAuthMode(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	srv, err := newServer(logrus.New(), cfg, "http://proxy.test", "18081")
	require.NoError(t, err)

	// OAuth user with matching org.
	rec := httptest.NewRecorder()
	req := requestWithOAuthUser(http.MethodPost, "/clickhouse", []string{"ethpandaops"})
	req.Header.Set("X-Datasource", "restricted")
	srv.mux.ServeHTTP(rec, req)

	assert.NotEqual(t, http.StatusForbidden, rec.Code, "oauth user with matching org should pass")

	// OAuth user without matching org.
	rec = httptest.NewRecorder()
	req = requestWithOAuthUser(http.MethodPost, "/clickhouse", []string{"wrong-org"})
	req.Header.Set("X-Datasource", "restricted")
	srv.mux.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestAuthorizerFilterDatasources(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	authorizer := newTestAuthorizer(t, logrus.New(), cfg)

	resp := DatasourcesResponse{
		ClickHouseInfo:     []types.DatasourceInfo{{Type: "clickhouse", Name: "restricted"}, {Type: "clickhouse", Name: "public"}, {Type: "clickhouse", Name: "unset"}, {Type: "clickhouse", Name: "unconfigured"}},
		PrometheusInfo:     []types.DatasourceInfo{{Type: "prometheus", Name: "internal"}},
		EmbeddingAvailable: true,
		EmbeddingModel:     "openai/text-embedding-3-small",
	}

	// Embedding is infrastructure metadata, not a per-user datasource — it must
	// survive filtering unconditionally regardless of org membership.
	assertEmbeddingPreserved := func(t *testing.T, filtered DatasourcesResponse) {
		t.Helper()
		assert.True(t, filtered.EmbeddingAvailable)
		assert.Equal(t, "openai/text-embedding-3-small", filtered.EmbeddingModel)
	}

	// User in ethpandaops — sees everything that has allowed_orgs set and
	// matching; never "unset" (empty allowed_orgs) or "unconfigured" (no rule).
	ctx := withAuthUser(context.Background(), &AuthUser{Groups: []string{"ethpandaops"}})
	filtered := authorizer.FilterDatasources(ctx, resp)
	assert.Equal(t, []string{"restricted", "public"}, datasourceNames(filtered.ClickHouseInfo))
	assert.Equal(t, []string{"internal"}, datasourceNames(filtered.PrometheusInfo))
	assertEmbeddingPreserved(t, filtered)

	// User in sigp — should see public clickhouse + internal prometheus.
	ctx = withAuthUser(context.Background(), &AuthUser{Groups: []string{"sigp"}})
	filtered = authorizer.FilterDatasources(ctx, resp)
	assert.Equal(t, []string{"public"}, datasourceNames(filtered.ClickHouseInfo))
	assert.Equal(t, []string{"internal"}, datasourceNames(filtered.PrometheusInfo))
	assertEmbeddingPreserved(t, filtered)

	// User in unknown org — only "*" datasources.
	ctx = withAuthUser(context.Background(), &AuthUser{Groups: []string{"unknown"}})
	filtered = authorizer.FilterDatasources(ctx, resp)
	assert.Equal(t, []string{"public"}, datasourceNames(filtered.ClickHouseInfo))
	assert.Empty(t, filtered.PrometheusInfo)
	assertEmbeddingPreserved(t, filtered)

	// No auth user — return everything.
	filtered = authorizer.FilterDatasources(context.Background(), resp)
	assert.Equal(t, resp, filtered)
}

func TestAuthorizerFilterDatasourcesEndpoint(t *testing.T) {
	t.Parallel()

	cfg := testConfig()
	srv, err := newServer(logrus.New(), cfg, "http://proxy.test", "18081")
	require.NoError(t, err)

	// User in ethpandaops — should see all datasources.
	rec := httptest.NewRecorder()
	req := requestWithProxyUser(http.MethodGet, "/datasources", []string{"ethpandaops"})
	srv.mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp DatasourcesResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
	assert.Contains(t, datasourceNames(resp.ClickHouseInfo), "restricted")
	assert.Contains(t, datasourceNames(resp.ClickHouseInfo), "public")

	assert.NotContains(t, datasourceNames(resp.ClickHouseInfo), "unset")

	// User in unknown org — should only see "*" datasources.
	rec = httptest.NewRecorder()
	req = requestWithProxyUser(http.MethodGet, "/datasources", []string{"unknown"})
	srv.mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	resp = DatasourcesResponse{}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
	assert.Equal(t, []string{"public"}, datasourceNames(resp.ClickHouseInfo))
}

func TestAuthorizerSelectsDatasourceVariants(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeNone},
		ClickHouse: []ClickHouseClusterConfig{
			{
				BaseDatasourceConfig: BaseDatasourceConfig{Name: "clickhouse-raw"},
				Variants: []ClickHouseClusterVariantConfig{
					{AllowedOrgs: []string{"ethpandaops:Core"}, Host: "internal.example.com", Database: "internal", Username: "internal", Password: "secret"},
					{AllowedOrgs: []string{AllowAllAuthenticated}, Host: "external.example.com", Database: "external", Username: "external", Password: "secret"},
				},
			},
		},
	}
	cfg.ApplyDefaults()
	require.NoError(t, cfg.Validate())

	authorizer := newTestAuthorizer(t, logrus.New(), cfg)
	chConfigs, _, _ := cfg.ToHandlerConfigs()
	resp := DatasourcesResponse{
		ClickHouseInfo: []types.DatasourceInfo{{Type: "clickhouse", Name: "clickhouse-raw"}},
	}

	coreCtx := withAuthUser(context.Background(), &AuthUser{Groups: []string{"ethpandaops:Core"}})
	filtered := authorizer.FilterDatasources(coreCtx, resp)
	assert.Equal(t, []string{"clickhouse-raw"}, datasourceNames(filtered.ClickHouseInfo))
	require.Len(t, filtered.ClickHouseInfo, 1)
	assert.Equal(t, "internal", filtered.ClickHouseInfo[0].Metadata["database"])
	assert.Equal(t, "internal", clickHouseUsernameForRoute(chConfigs, authorizer, coreCtx))

	nonCoreCtx := withAuthUser(context.Background(), &AuthUser{Groups: []string{"other-org"}})
	filtered = authorizer.FilterDatasources(nonCoreCtx, resp)
	assert.Equal(t, []string{"clickhouse-raw"}, datasourceNames(filtered.ClickHouseInfo))
	require.Len(t, filtered.ClickHouseInfo, 1)
	assert.Equal(t, "external", filtered.ClickHouseInfo[0].Metadata["database"])
	assert.Equal(t, "external", clickHouseUsernameForRoute(chConfigs, authorizer, nonCoreCtx))
}

func TestAuthorizerDeniesWhenNoDatasourceVariantMatches(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeNone},
		ClickHouse: []ClickHouseClusterConfig{
			{
				BaseDatasourceConfig: BaseDatasourceConfig{Name: "clickhouse-raw"},
				Variants: []ClickHouseClusterVariantConfig{
					{
						AllowedOrgs: []string{"ethpandaops:Core"},
						Host:        "clickhouse.internal.example.com",
						Username:    "pandaproxy_internal",
						Password:    "secret",
					},
				},
			},
		},
	}
	cfg.ApplyDefaults()
	require.NoError(t, cfg.Validate())

	authorizer := newTestAuthorizer(t, logrus.New(), cfg)
	ctx := withAuthUser(context.Background(), &AuthUser{Groups: []string{"other-org"}})

	assert.False(t, authorizer.isAllowed(ctx, "clickhouse", "clickhouse-raw"))

	_, ok := authorizer.routeName(ctx, "clickhouse", "clickhouse-raw")
	assert.False(t, ok)

	filtered := authorizer.FilterDatasources(ctx, DatasourcesResponse{
		ClickHouseInfo: []types.DatasourceInfo{{Type: "clickhouse", Name: "clickhouse-raw"}},
	})
	assert.Empty(t, filtered.ClickHouseInfo)
}

func TestAuthenticatedUserWithNoOrgsCannotUseRestrictedVariant(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeNone},
		ClickHouse: []ClickHouseClusterConfig{
			{
				BaseDatasourceConfig: BaseDatasourceConfig{Name: "clickhouse-raw"},
				Variants: []ClickHouseClusterVariantConfig{
					{AllowedOrgs: []string{"ethpandaops:Core"}, Host: "clickhouse.internal.example.com", Username: "internal", Password: "secret"},
				},
			},
		},
	}
	cfg.ApplyDefaults()
	require.NoError(t, cfg.Validate())

	authorizer := newTestAuthorizer(t, logrus.New(), cfg)
	resp := DatasourcesResponse{
		ClickHouseInfo: []types.DatasourceInfo{{Type: "clickhouse", Name: "clickhouse-raw"}},
	}

	for _, tt := range []struct {
		name   string
		groups []string
	}{
		{name: "nil groups", groups: nil},
		{name: "empty groups", groups: []string{}},
	} {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := withAuthUser(context.Background(), &AuthUser{Groups: tt.groups})
			assert.False(t, authorizer.isAllowed(ctx, "clickhouse", "clickhouse-raw"))
			assert.Empty(t, authorizer.FilterDatasources(ctx, resp).ClickHouseInfo)
		})
	}
}

func TestDatasourceVariantsRejectTopLevelBackendFields(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		cfg     ServerConfig
		wantErr string
	}{
		{
			name: "clickhouse",
			cfg: ServerConfig{
				Auth: AuthConfig{Mode: AuthModeNone},
				ClickHouse: []ClickHouseClusterConfig{
					{
						BaseDatasourceConfig: BaseDatasourceConfig{Name: "mixed"},
						Host:                 "top-level.example.com",
						Variants: []ClickHouseClusterVariantConfig{
							{Host: "variant.example.com", Username: "variant", Password: "secret"},
						},
					},
				},
			},
			wantErr: `clickhouse[0] "mixed" cannot mix top-level backend fields with variants`,
		},
		{
			name: "prometheus",
			cfg: ServerConfig{
				Auth: AuthConfig{Mode: AuthModeNone},
				Prometheus: []PrometheusInstanceConfig{
					{
						BaseDatasourceConfig: BaseDatasourceConfig{Name: "mixed"},
						URL:                  "https://top-level.example.com",
						Variants: []PrometheusInstanceVariantConfig{
							{URL: "https://variant.example.com"},
						},
					},
				},
			},
			wantErr: `prometheus[0] "mixed" cannot mix top-level backend fields with variants`,
		},
		{
			name: "top-level allowed_orgs",
			cfg: ServerConfig{
				Auth: AuthConfig{Mode: AuthModeNone},
				Prometheus: []PrometheusInstanceConfig{
					{
						BaseDatasourceConfig: BaseDatasourceConfig{Name: "mixed", AllowedOrgs: []string{"ethpandaops:Core"}},
						Variants: []PrometheusInstanceVariantConfig{
							{URL: "https://variant.example.com"},
						},
					},
				},
			},
			wantErr: `prometheus[0] "mixed" cannot set top-level allowed_orgs with variants`,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tt.cfg.ApplyDefaults()
			err := tt.cfg.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestDatasourceVariantMiddlewareRoutesToSelectedBackend(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name       string
		path       string
		datasource string
		config     func(internal, external *httptest.Server) ServerConfig
	}{
		{
			name:       "clickhouse",
			path:       "/clickhouse",
			datasource: "clickhouse-raw",
			config: func(internal, external *httptest.Server) ServerConfig {
				internalHost, internalPort := clickHouseServerAddr(t, internal)
				externalHost, externalPort := clickHouseServerAddr(t, external)

				return ServerConfig{
					Auth: AuthConfig{Mode: AuthModeNone},
					ClickHouse: []ClickHouseClusterConfig{
						{
							BaseDatasourceConfig: BaseDatasourceConfig{Name: "clickhouse-raw"},
							Variants: []ClickHouseClusterVariantConfig{
								{AllowedOrgs: []string{"ethpandaops:Core"}, Host: internalHost, Port: internalPort, Username: "internal", Password: "secret"},
								{AllowedOrgs: []string{AllowAllAuthenticated}, Host: externalHost, Port: externalPort, Username: "external", Password: "secret"},
							},
						},
					},
				}
			},
		},
		{
			name:       "prometheus",
			path:       "/prometheus/api/v1/query",
			datasource: "prometheus-main",
			config: func(internal, external *httptest.Server) ServerConfig {
				return ServerConfig{
					Auth: AuthConfig{Mode: AuthModeNone},
					Prometheus: []PrometheusInstanceConfig{
						{
							BaseDatasourceConfig: BaseDatasourceConfig{Name: "prometheus-main"},
							Variants: []PrometheusInstanceVariantConfig{
								{AllowedOrgs: []string{"ethpandaops:Core"}, URL: internal.URL, Username: "internal"},
								{AllowedOrgs: []string{AllowAllAuthenticated}, URL: external.URL, Username: "external"},
							},
						},
					},
				}
			},
		},
	} {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			internal := upstreamAuthServer("internal")
			defer internal.Close()

			external := upstreamAuthServer("external")
			defer external.Close()

			cfg := tt.config(internal, external)
			cfg.ApplyDefaults()

			srv, err := newServer(logrus.New(), cfg, "http://proxy.test", "18081")
			require.NoError(t, err)

			for _, reqCase := range []struct {
				name   string
				groups []string
				want   string
			}{
				{name: "core", groups: []string{"ethpandaops:Core"}, want: "internal:internal"},
				{name: "catch-all", groups: []string{"other-org"}, want: "external:external"},
			} {
				reqCase := reqCase
				t.Run(reqCase.name, func(t *testing.T) {
					rec := httptest.NewRecorder()
					req := requestWithProxyUser(http.MethodGet, tt.path, reqCase.groups)
					req.Header.Set("X-Datasource", tt.datasource)
					srv.mux.ServeHTTP(rec, req)

					require.Equal(t, http.StatusOK, rec.Code)
					assert.Equal(t, reqCase.want, rec.Body.String())
				})
			}
		})
	}
}

func TestAuthorizerEthnode(t *testing.T) {
	t.Parallel()

	const beaconPath = "/beacon/mainnet/lighthouse/eth/v1/node/version"

	for _, tt := range []struct {
		name        string
		allowedOrgs []string
		groups      []string
		wantAllowed bool
	}{
		{name: "matching org", allowedOrgs: []string{"ethpandaops"}, groups: []string{"ethpandaops"}, wantAllowed: true},
		{name: "wrong org", allowedOrgs: []string{"ethpandaops"}, groups: []string{"other"}},
		{name: "no allowed_orgs denies everyone", groups: []string{"ethpandaops"}},
		{name: "wildcard allows group-less identity", allowedOrgs: []string{AllowAllAuthenticated}, groups: []string{"panda-ci"}, wantAllowed: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := ServerConfig{
				Auth: AuthConfig{Mode: AuthModeNone},
				ClickHouse: []ClickHouseClusterConfig{
					{BaseDatasourceConfig: BaseDatasourceConfig{Name: "ch", AllowedOrgs: []string{AllowAllAuthenticated}}, Host: "example.com", Port: 8123, Username: "u", Password: "p"},
				},
				EthNode: &EthNodeInstanceConfig{
					BaseDatasourceConfig: BaseDatasourceConfig{AllowedOrgs: tt.allowedOrgs},
					Username:             "u",
					Password:             "p",
				},
			}
			cfg.ApplyDefaults()

			srv, err := newServer(logrus.New(), cfg, "http://proxy.test", "18081")
			require.NoError(t, err)

			rec := httptest.NewRecorder()
			req := requestWithProxyUser(http.MethodGet, beaconPath, tt.groups)
			srv.mux.ServeHTTP(rec, req)

			if tt.wantAllowed {
				assert.NotEqual(t, http.StatusForbidden, rec.Code)
			} else {
				assert.Equal(t, http.StatusForbidden, rec.Code)
			}

			// The listing must agree with the route.
			rec = httptest.NewRecorder()
			req = requestWithProxyUser(http.MethodGet, "/datasources", tt.groups)
			srv.mux.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)

			var resp DatasourcesResponse
			require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
			assert.Equal(t, tt.wantAllowed, resp.EthNodeAvailable)

			// None mode (no user) is unrestricted.
			ctx := context.Background()
			assert.True(t, srv.authorizer.isAllowed(ctx, "ethnode", ""))
			assert.True(t, srv.authorizer.FilterDatasources(ctx, DatasourcesResponse{EthNodeAvailable: true}).EthNodeAvailable)
		})
	}
}

func TestAuthorizerVariantWithoutAllowedOrgsIsUnreachable(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeNone},
		ClickHouse: []ClickHouseClusterConfig{
			{
				BaseDatasourceConfig: BaseDatasourceConfig{Name: "clickhouse-raw"},
				Variants: []ClickHouseClusterVariantConfig{
					{AllowedOrgs: []string{"ethpandaops:Core"}, Host: "internal.example.com", Database: "internal", Username: "internal", Password: "secret"},
					{Host: "external.example.com", Database: "external", Username: "external", Password: "secret"},
				},
			},
		},
	}
	cfg.ApplyDefaults()
	require.NoError(t, cfg.Validate())

	authorizer := newTestAuthorizer(t, logrus.New(), cfg)
	chConfigs, _, _ := cfg.ToHandlerConfigs()

	// The variant without allowed_orgs is not a catch-all.
	otherCtx := withAuthUser(context.Background(), &AuthUser{Groups: []string{"other-org"}})
	assert.False(t, authorizer.isAllowed(otherCtx, "clickhouse", "clickhouse-raw"))

	coreCtx := withAuthUser(context.Background(), &AuthUser{Groups: []string{"ethpandaops:Core"}})
	assert.Equal(t, "internal", clickHouseUsernameForRoute(chConfigs, authorizer, coreCtx))

	// None mode still selects the first variant.
	assert.Equal(t, "internal", clickHouseUsernameForRoute(chConfigs, authorizer, context.Background()))
}

func TestAuthorizerRouteTypes(t *testing.T) {
	t.Parallel()

	gated := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeNone},
		EthNode: &EthNodeInstanceConfig{
			BaseDatasourceConfig: BaseDatasourceConfig{AllowedOrgs: []string{"ethpandaops"}},
			Username:             "u",
			Password:             "p",
		},
		Faucet:  &FaucetInstanceConfig{AllowedOrgs: []string{"ethpandaops:Core"}},
		GitHub:  &GitHubAPIConfig{Token: "t", AllowedOrgs: []string{"ethpandaops"}},
		Uploads: &UploadsConfig{Bucket: "b", AllowedOrgs: []string{AllowAllAuthenticated}},
	}

	// Features configured without allowed_orgs. The faucet is enabled through
	// the ethnode credential fallback; ethnode's "*" must not extend to it.
	unset := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeNone},
		EthNode: &EthNodeInstanceConfig{
			BaseDatasourceConfig: BaseDatasourceConfig{AllowedOrgs: []string{AllowAllAuthenticated}},
			Username:             "u",
			Password:             "p",
		},
		GitHub:  &GitHubAPIConfig{Token: "t"},
		Uploads: &UploadsConfig{Bucket: "b"},
	}

	noUser := []string{"<none>"}

	for _, tt := range []struct {
		name        string
		cfg         ServerConfig
		path        string
		groups      []string // noUser = no authenticated user (auth mode none)
		wantAllowed bool
	}{
		{name: "github matching org", cfg: gated, path: "/github/workflows/dispatch", groups: []string{"ethpandaops"}, wantAllowed: true},
		{name: "github other org", cfg: gated, path: "/github/workflows/dispatch", groups: []string{"panda-ci"}},
		{name: "uploads wildcard", cfg: gated, path: "/uploads", groups: []string{"panda-ci"}, wantAllowed: true},
		{name: "faucet matching org", cfg: gated, path: "/faucet/mainnet/claim", groups: []string{"ethpandaops:Core"}, wantAllowed: true},
		{name: "faucet other org", cfg: gated, path: "/faucet/mainnet/claim", groups: []string{"ethpandaops"}},
		{name: "ethnode execution route", cfg: gated, path: "/execution/mainnet/geth", groups: []string{"panda-ci"}},
		{name: "datasources listing", cfg: gated, path: "/datasources", groups: []string{"panda-ci"}, wantAllowed: true},
		{name: "embed v1", cfg: gated, path: "/embed", groups: []string{"panda-ci"}, wantAllowed: true},
		{name: "embedding v2 check", cfg: gated, path: "/v2/embedding/check", groups: []string{}, wantAllowed: true},
		{name: "embedding v3", cfg: gated, path: "/v3/embedding", groups: []string{"panda-ci"}, wantAllowed: true},
		{name: "unrecognised path", cfg: gated, path: "/something-else", groups: []string{"ethpandaops"}},
		{name: "unrecognised embedding version", cfg: gated, path: "/v4/embedding", groups: []string{"ethpandaops"}},
		{name: "github without allowed_orgs", cfg: unset, path: "/github/workflows/dispatch", groups: []string{"ethpandaops"}},
		{name: "uploads without allowed_orgs", cfg: unset, path: "/uploads", groups: []string{"ethpandaops"}},
		{name: "faucet without allowed_orgs", cfg: unset, path: "/faucet/mainnet/claim", groups: []string{"ethpandaops"}},
		{name: "ethnode wildcard", cfg: unset, path: "/beacon/mainnet/lighthouse", groups: []string{"panda-ci"}, wantAllowed: true},
		{name: "none mode github", cfg: unset, path: "/github/workflows/dispatch", groups: noUser, wantAllowed: true},
		{name: "none mode uploads", cfg: unset, path: "/uploads", groups: noUser, wantAllowed: true},
		{name: "none mode faucet", cfg: unset, path: "/faucet/mainnet/claim", groups: noUser, wantAllowed: true},
		{name: "none mode unrecognised path", cfg: unset, path: "/something-else", groups: noUser, wantAllowed: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			authorizer := newTestAuthorizer(t, logrus.New(), tt.cfg)
			handler := authorizer.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))

			req := httptest.NewRequest(http.MethodPost, tt.path, nil)
			if len(tt.groups) != 1 || tt.groups[0] != noUser[0] {
				req = requestWithProxyUser(http.MethodPost, tt.path, tt.groups)
			}

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if tt.wantAllowed {
				assert.Equal(t, http.StatusOK, rec.Code)
			} else {
				assert.Equal(t, http.StatusForbidden, rec.Code)
			}
		})
	}
}

func TestNewAuthorizerWarnsAboutUnreachableRules(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		ClickHouse: []ClickHouseClusterConfig{
			{BaseDatasourceConfig: BaseDatasourceConfig{Name: "unset"}},
			{BaseDatasourceConfig: BaseDatasourceConfig{Name: "set", AllowedOrgs: []string{AllowAllAuthenticated}}},
		},
		Prometheus: []PrometheusInstanceConfig{
			{
				BaseDatasourceConfig: BaseDatasourceConfig{Name: "prom"},
				Variants: []PrometheusInstanceVariantConfig{
					{AllowedOrgs: []string{"ethpandaops:Core"}, URL: "https://internal.example.com"},
					{URL: "https://external.example.com"},
				},
			},
		},
		EthNode: &EthNodeInstanceConfig{Username: "u", Password: "p"},
		GitHub:  &GitHubAPIConfig{Token: "t", AllowedOrgs: []string{"ethpandaops"}},
	}

	warnings := func(mode AuthMode) []*logrus.Entry {
		cfg := cfg
		cfg.Auth.Mode = mode

		log, hook := logtest.NewNullLogger()
		newTestAuthorizer(t, log, cfg)

		var entries []*logrus.Entry
		for _, entry := range hook.AllEntries() {
			if entry.Level == logrus.WarnLevel {
				entries = append(entries, entry)
			}
		}

		return entries
	}

	// ethnode, then the faucet that inherits the ethnode credential.
	entries := warnings(AuthModeOIDC)
	require.Len(t, entries, 4)

	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		key, _ := entry.Data["rule"].(string)
		if variant, ok := entry.Data["variant"]; ok {
			key += " variant " + strconv.Itoa(variant.(int))
		}

		got = append(got, key)
		assert.Contains(t, entry.Message, `"*"`)
	}

	assert.Equal(t, []string{"clickhouse:unset", "ethnode", "faucet", "prometheus:prom variant 1"}, got)

	// Without authentication nothing is unreachable, so nothing is logged.
	assert.Empty(t, warnings(AuthModeNone))
}

func upstreamAuthServer(label string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, _, _ := r.BasicAuth()
		_, _ = w.Write([]byte(label + ":" + username))
	}))
}

func clickHouseServerAddr(t *testing.T, srv *httptest.Server) (string, int) {
	t.Helper()

	host, portValue, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)

	port, err := strconv.Atoi(portValue)
	require.NoError(t, err)

	return host, port
}

func clickHouseUsernameForRoute(configs []handlers.ClickHouseConfig, authorizer *Authorizer, ctx context.Context) string {
	routeName, ok := authorizer.routeName(ctx, "clickhouse", "clickhouse-raw")
	if !ok {
		return ""
	}

	for _, cfg := range configs {
		name := cfg.Name
		if cfg.RouteName != "" {
			name = cfg.RouteName
		}
		if routeName == name {
			return cfg.Username
		}
	}

	return ""
}

func requestAsUser(method, path, principalID string, groups []string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	ctx := withAuthUser(req.Context(), &AuthUser{
		Issuer:        "https://issuer.example",
		Subject:       "example-user",
		Username:      "example-user",
		Groups:        groups,
		PrincipalType: PrincipalTypeUser,
		PrincipalID:   principalID,
	})

	return req.WithContext(ctx)
}

func TestAuthorizationPolicies(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeOIDC},
		ClickHouse: []ClickHouseClusterConfig{
			{BaseDatasourceConfig: BaseDatasourceConfig{Name: "public", AllowedOrgs: []string{AllowAllAuthenticated}}, Host: "example.com", Port: 8123, Username: "u", Password: "p"},
			{
				BaseDatasourceConfig: BaseDatasourceConfig{Name: "raw"},
				Variants: []ClickHouseClusterVariantConfig{
					{AllowedOrgs: []string{"core"}, Host: "example.com", Port: 8123, Username: "internal", Password: "p"},
					{AllowedOrgs: []string{AllowAllAuthenticated}, Host: "example.com", Port: 8123, Username: "external", Password: "p"},
				},
			},
		},
		GitHub: &GitHubAPIConfig{Token: "t", AllowedOrgs: []string{"core"}},
		Authorization: AuthorizationConfig{Policies: `
			@id("grant-github")
			permit (principal == User::"github:1001", action == Action::"use", resource == Feature::"github");

			@id("bot-github")
			permit (principal == ServiceAccount::"bot", action == Action::"use", resource == Feature::"github");

			@id("members-only")
			forbid (principal, action, resource) unless { principal in Group::"members" };
		`},
	}

	a := newTestAuthorizer(t, logrus.New(), cfg)

	as := func(principalType, principalID string, groups ...string) context.Context {
		return withAuthUser(context.Background(), &AuthUser{
			Issuer: "https://issuer.example", Subject: "s", Username: "s", Groups: groups,
			PrincipalType: principalType, PrincipalID: principalID,
		})
	}

	tests := []struct {
		name      string
		ctx       context.Context
		dsType    string
		dsName    string
		wantOK    bool
		wantRoute string
	}{
		{name: "user granted by id", ctx: as(PrincipalTypeUser, "github:1001", "members"), dsType: "github", wantOK: true},
		{name: "other user with the same groups", ctx: as(PrincipalTypeUser, "github:1002", "members"), dsType: "github"},
		{name: "service account with the user's id", ctx: as(PrincipalTypeService, "github:1001", "members"), dsType: "github"},
		{name: "service account granted by id", ctx: as(PrincipalTypeService, "bot", "members"), dsType: "github", wantOK: true},
		{
			name:   "unasserted subject equal to the id",
			ctx:    withAuthUser(context.Background(), &AuthUser{Subject: "github:1001", Username: "u", Groups: []string{"members"}}),
			dsType: "github",
		},
		{name: "forbid overrides the id grant", ctx: as(PrincipalTypeUser, "github:1001"), dsType: "github"},
		{name: "forbid overrides allowed_orgs wildcard", ctx: as(PrincipalTypeUser, "github:1001"), dsType: "clickhouse", dsName: "public"},
		{name: "allowed_orgs still grants", ctx: as(PrincipalTypeUser, "github:1002", "members", "core"), dsType: "github", wantOK: true},
		{name: "first permitted variant wins", ctx: as(PrincipalTypeUser, "github:1002", "members", "core"), dsType: "clickhouse", dsName: "raw", wantOK: true, wantRoute: datasourceVariantRouteName("raw", 0)},
		{name: "later variant for other groups", ctx: as(PrincipalTypeUser, "github:1002", "members"), dsType: "clickhouse", dsName: "raw", wantOK: true, wantRoute: datasourceVariantRouteName("raw", 1)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			route, ok := a.routeName(tt.ctx, tt.dsType, tt.dsName)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.wantRoute, route)
		})
	}
}

func TestAuthorizationPoliciesValidation(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		policies string
		wantErr  string
	}{
		{name: "valid", policies: `permit (principal in Group::"core", action == Action::"query", resource is Datasource) when { resource.kind == "clickhouse" };`},
		{name: "unknown action", policies: `permit (principal, action == Action::"delete", resource);`, wantErr: "delete"},
		{name: "unknown entity type", policies: `permit (principal in Team::"core", action, resource);`, wantErr: "Team"},
		{name: "unknown attribute", policies: `permit (principal is User, action, resource) when { principal.email == "a" };`, wantErr: "email"},
		{name: "action on wrong resource type", policies: `permit (principal, action == Action::"query", resource == Feature::"github");`, wantErr: "applicable action"},
		{name: "reserved id", policies: `@id("allowed_orgs:x") permit (principal, action, resource);`, wantErr: "reserved"},
		{name: "duplicate id", policies: `@id("a") permit (principal, action, resource); @id("a") permit (principal, action, resource);`, wantErr: "duplicate"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := testConfig()
			cfg.Authorization.Policies = tt.policies

			err := cfg.Validate()
			if tt.wantErr == "" {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestAuditRecordsAuthorizationDecision(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeNone},
		ClickHouse: []ClickHouseClusterConfig{
			{BaseDatasourceConfig: BaseDatasourceConfig{Name: "ch", AllowedOrgs: []string{"core"}}, Host: "example.com", Port: 8123, Username: "u", Password: "p"},
		},
		GitHub: &GitHubAPIConfig{Token: "t"},
		Audit:  AuditConfig{Enabled: true},
		Authorization: AuthorizationConfig{Policies: `
			@id("grant-github")
			permit (principal == User::"github:1001", action == Action::"use", resource == Feature::"github");
		`},
	}
	cfg.ApplyDefaults()

	log, hook := logtest.NewNullLogger()
	srv, err := newServer(log, cfg, "http://proxy.test", "18081")
	require.NoError(t, err)

	for _, tt := range []struct {
		principalID  string
		wantAllowed  bool
		wantPolicies []string
	}{
		{principalID: "github:1001", wantAllowed: true, wantPolicies: []string{"grant-github"}},
		{principalID: "github:1002"},
	} {
		srv.mux.ServeHTTP(httptest.NewRecorder(), requestAsUser(http.MethodPost, "/github/actions/run-status", tt.principalID, nil))

		entry := lastAuditEntry(t, hook)
		assert.Equal(t, `User::"`+tt.principalID+`"`, entry.Data["authz_principal"])
		assert.Equal(t, `Action::"use"`, entry.Data["authz_action"])
		assert.Equal(t, `Feature::"github"`, entry.Data["authz_resource"])
		assert.Equal(t, tt.wantAllowed, entry.Data["authz_allowed"])
		assert.Equal(t, tt.wantPolicies, entry.Data["authz_policies"])
	}
}

func TestAuthorizationFailsClosedOnForbidError(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		Auth:   AuthConfig{Mode: AuthModeOIDC},
		GitHub: &GitHubAPIConfig{Token: "t", AllowedOrgs: []string{AllowAllAuthenticated}},
		Authorization: AuthorizationConfig{Policies: `
			@id("overflowing-forbid")
			forbid (principal, action, resource) when { 9223372036854775807 + 1 > 0 };
		`},
	}

	a := newTestAuthorizer(t, logrus.New(), cfg)
	ctx := withAuthUser(context.Background(), &AuthUser{Subject: "s", Username: "s"})
	ctx, decision := withAuthzDecision(ctx)

	_, ok := a.routeName(ctx, "github", "")
	assert.False(t, ok)
	assert.False(t, decision.Allowed)
	assert.Equal(t, []string{"overflowing-forbid"}, decision.Policies)
}

func TestNamedVariantsKeepPolicyMeaningWhenReordered(t *testing.T) {
	t.Parallel()

	internal := ClickHouseClusterVariantConfig{Name: "internal", AllowedOrgs: []string{"core"}, Host: "example.com", Port: 8123, Username: "internal", Password: "p"}
	external := ClickHouseClusterVariantConfig{Name: "external", Host: "example.com", Port: 8123, Username: "external", Password: "p"}

	for _, order := range [][]ClickHouseClusterVariantConfig{{internal, external}, {external, internal}} {
		cfg := ServerConfig{
			Auth:       AuthConfig{Mode: AuthModeOIDC},
			ClickHouse: []ClickHouseClusterConfig{{BaseDatasourceConfig: BaseDatasourceConfig{Name: "raw"}, Variants: order}},
			Authorization: AuthorizationConfig{Policies: `
				permit (principal in Group::"guests", action == Action::"query", resource == Datasource::"clickhouse/raw#external");
			`},
		}

		a := newTestAuthorizer(t, logrus.New(), cfg)
		route, ok := a.routeName(withAuthUser(context.Background(), &AuthUser{Subject: "s", Username: "s", Groups: []string{"guests"}}), "clickhouse", "raw")
		require.True(t, ok)

		externalIndex := slices.IndexFunc(order, func(v ClickHouseClusterVariantConfig) bool { return v.Name == "external" })
		assert.Equal(t, datasourceVariantRouteName("raw", externalIndex), route, "guest must get the external credential in either order")
	}

	cfg := testConfig()
	cfg.ClickHouse = []ClickHouseClusterConfig{{BaseDatasourceConfig: BaseDatasourceConfig{Name: "raw"}, Variants: []ClickHouseClusterVariantConfig{internal, internal}}}
	require.ErrorContains(t, cfg.Validate(), "not unique")
}

func TestDelegationGrantIDsMustNotNameAnotherDatasourcesVariant(t *testing.T) {
	t.Parallel()

	everyone := []string{AllowAllAuthenticated}
	// Variant "b" of "a" is Datasource::"clickhouse/a#b", the id a delegation
	// grant of the datasource "a#b" adds to context.datasources.
	a := ClickHouseClusterConfig{BaseDatasourceConfig: BaseDatasourceConfig{Name: "a"}, Variants: []ClickHouseClusterVariantConfig{
		{Name: "b", AllowedOrgs: everyone, Host: "a.example", Username: "u", Password: "p"},
	}}
	ab := ClickHouseClusterConfig{BaseDatasourceConfig: BaseDatasourceConfig{Name: "a#b"}, Variants: []ClickHouseClusterVariantConfig{
		{AllowedOrgs: everyone, Host: "ab.example", Username: "u", Password: "p"},
	}}

	for _, order := range [][]ClickHouseClusterConfig{{a, ab}, {ab, a}} {
		cfg := ServerConfig{Auth: AuthConfig{Mode: AuthModeOIDC}, ClickHouse: order}

		_, err := NewAuthorizer(logrus.New(), cfg)
		require.ErrorContains(t, err, `not unique (rename the datasource or variant): Datasource::"clickhouse/a#b"`)
	}
}

func workflowTestConfig(policies string) ServerConfig {
	cfg := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeOIDC, Issuers: []OIDCIssuerConfig{{IssuerURL: "https://issuer.example", ClientID: "panda-proxy"}}},
		ClickHouse: []ClickHouseClusterConfig{
			{BaseDatasourceConfig: BaseDatasourceConfig{Name: "ch", AllowedOrgs: []string{AllowAllAuthenticated}}, Host: "example.com", Port: 8123, Username: "u", Password: "p"},
		},
		GitHub: &GitHubAPIConfig{
			Token: "t",
			Workflows: []GitHubWorkflowConfig{{
				ID:         "integration",
				Repository: "example-org/tests",
				Workflow:   "integration.yaml",
				Ref:        "main",
				Inputs:     map[string]GitHubWorkflowInputConfig{"mode": {Enum: []string{"fast"}}},
			}},
		},
		Authorization: AuthorizationConfig{Policies: policies},
	}
	cfg.ApplyDefaults()

	return cfg
}

func TestWorkflowDispatchAuthorization(t *testing.T) {
	t.Parallel()

	srv, err := newServer(logrus.New(), workflowTestConfig(`
		permit (principal == User::"github:1001", action == Action::"dispatch", resource == Workflow::"integration");
	`), "http://proxy.test", "18081")
	require.NoError(t, err)

	asUser := func(id string) context.Context {
		return withAuthUser(context.Background(), &AuthUser{Subject: "s", Username: "s", PrincipalType: PrincipalTypeUser, PrincipalID: id})
	}

	assert.True(t, srv.authorizer.AuthorizeWorkflow(asUser("github:1001"), "dispatch", "integration", false))
	assert.False(t, srv.authorizer.AuthorizeWorkflow(asUser("github:1001"), "read", "integration", false))
	assert.False(t, srv.authorizer.AuthorizeWorkflow(asUser("github:1002"), "dispatch", "integration", false))
	assert.False(t, srv.authorizer.AuthorizeWorkflow(asUser("github:1001"), "dispatch", "other", false))

	// Through the route: an undeclared input is a 400, which is only reachable
	// once authorization passed.
	body := `{"workflow":"integration","inputs":{"extra":"x"}}`
	for _, tt := range []struct {
		principalID string
		want        int
	}{
		{principalID: "github:1001", want: http.StatusBadRequest},
		{principalID: "github:1002", want: http.StatusForbidden},
	} {
		rec := httptest.NewRecorder()
		req := requestAsUser(http.MethodPost, "/workflows/dispatch", tt.principalID, nil)
		req.Body = io.NopCloser(strings.NewReader(body))
		srv.authorizer.Middleware()(srv.workflowsHandler).ServeHTTP(rec, req)
		assert.Equal(t, tt.want, rec.Code, "%s: %s", tt.principalID, rec.Body.String())
	}

	assert.False(t, srv.authorizer.AuthorizeWorkflow(context.Background(), "dispatch", "integration", false), "no user with auth required")

	anonymous := workflowTestConfig("")
	anonymous.Auth = AuthConfig{Mode: AuthModeNone}
	require.ErrorContains(t, anonymous.Validate(), "requires authentication")
}

func TestGitHubRouteServesPermittedWorkflowsWithoutTheFeature(t *testing.T) {
	t.Parallel()

	srv, err := newServer(logrus.New(), workflowTestConfig(`
		permit (principal == User::"github:1001", action == Action::"dispatch", resource == Workflow::"integration");
		permit (principal == User::"github:1003", action == Action::"use", resource == Feature::"github");
	`), "http://proxy.test", "18081")
	require.NoError(t, err)

	trigger := func(workflow, ref string) string {
		return `{"repository":"example-org/tests","workflow":"` + workflow + `","ref":"` + ref + `","inputs":{"extra":"x"}}`
	}

	for _, tt := range []struct {
		name        string
		principalID string
		body        string
		want        int
		wantBody    string
	}{
		{name: "feature holder reaches the github handler", principalID: "github:1003", body: `{}`, want: http.StatusBadRequest, wantBody: "repository is required"},
		{name: "permitted workflow is validated as a dispatch", principalID: "github:1001", body: trigger("integration.yaml", "main"), want: http.StatusBadRequest, wantBody: "is not allowed for workflow"},
		{name: "workflow not permitted", principalID: "github:1002", body: trigger("integration.yaml", "main"), want: http.StatusForbidden},
		{name: "file not in the allowlist", principalID: "github:1001", body: trigger("deploy.yaml", "main"), want: http.StatusForbidden},
		{name: "ref other than the pinned one", principalID: "github:1001", body: trigger("integration.yaml", "other"), want: http.StatusForbidden},
	} {
		rec := httptest.NewRecorder()
		req := requestAsUser(http.MethodPost, "/github/actions/trigger", tt.principalID, nil)
		req.Body = io.NopCloser(strings.NewReader(tt.body))
		srv.authorizer.Middleware()(srv.githubHandler).ServeHTTP(rec, req)
		assert.Equal(t, tt.want, rec.Code, "%s: %s", tt.name, rec.Body.String())
		assert.Contains(t, rec.Body.String(), tt.wantBody, tt.name)
	}
}

func TestWorkflowConfigValidation(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		mutate  func(*GitHubWorkflowConfig)
		wantErr string
	}{
		{name: "valid", mutate: func(*GitHubWorkflowConfig) {}},
		{name: "bad id", mutate: func(w *GitHubWorkflowConfig) { w.ID = "Integration Tests" }, wantErr: "id"},
		{name: "workflow path", mutate: func(w *GitHubWorkflowConfig) { w.Workflow = "../x.yaml" }, wantErr: "workflow must be"},
		{name: "repository", mutate: func(w *GitHubWorkflowConfig) { w.Repository = "tests" }, wantErr: "owner/name"},
		{name: "missing ref", mutate: func(w *GitHubWorkflowConfig) { w.Ref = "" }, wantErr: "ref is required"},
		{name: "two constraints", mutate: func(w *GitHubWorkflowConfig) {
			w.Inputs["mode"] = GitHubWorkflowInputConfig{Enum: []string{"a"}, Pattern: "a"}
		}, wantErr: "exactly one"},
		{name: "no constraint", mutate: func(w *GitHubWorkflowConfig) { w.Inputs["mode"] = GitHubWorkflowInputConfig{} }, wantErr: "exactly one"},
		{name: "format without schema", mutate: func(w *GitHubWorkflowConfig) {
			w.Inputs["mode"] = GitHubWorkflowInputConfig{Pattern: "a", Format: "yaml"}
		}, wantErr: "format only"},
		{name: "bad pattern", mutate: func(w *GitHubWorkflowConfig) { w.Inputs["mode"] = GitHubWorkflowInputConfig{Pattern: "("} }, wantErr: "pattern"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := workflowTestConfig("")
			tt.mutate(&cfg.GitHub.Workflows[0])

			err := cfg.Validate()
			if tt.wantErr == "" {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestAuthorizerRejectsCollidingResources(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeOIDC},
		ClickHouse: []ClickHouseClusterConfig{
			{BaseDatasourceConfig: BaseDatasourceConfig{Name: "raw#external", AllowedOrgs: []string{AllowAllAuthenticated}}, Host: "example.com", Port: 8123},
			{BaseDatasourceConfig: BaseDatasourceConfig{Name: "raw"}, Variants: []ClickHouseClusterVariantConfig{
				{Name: "external", AllowedOrgs: []string{"core"}, Host: "example.com", Port: 8123},
			}},
		},
	}

	_, err := NewAuthorizer(logrus.New(), cfg)
	require.ErrorContains(t, err, `Datasource::"clickhouse/raw#external"`)

	numeric := testConfig()
	numeric.ClickHouse = []ClickHouseClusterConfig{{BaseDatasourceConfig: BaseDatasourceConfig{Name: "raw"}, Variants: []ClickHouseClusterVariantConfig{{Name: "1", Host: "example.com"}}}}
	require.ErrorContains(t, numeric.Validate(), "must match")
}

func TestWorkflowSelectorConfigValidation(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		workflow string
		inputs   map[string]GitHubWorkflowInputConfig
		wantErr  string
	}{
		{name: "valid", workflow: "build-push-{client}.yml", inputs: map[string]GitHubWorkflowInputConfig{"client": {Pattern: "[a-z]+"}}},
		{name: "undeclared selector", workflow: "build-push-{client}.yml", wantErr: "must name an input"},
		{name: "schema selector", workflow: "build-push-{client}.yml", inputs: map[string]GitHubWorkflowInputConfig{"client": {Schema: map[string]any{"type": "string"}}}, wantErr: "must name an input"},
		{name: "two selectors", workflow: "{a}-{b}.yml", inputs: map[string]GitHubWorkflowInputConfig{"a": {Enum: []string{"x"}}, "b": {Enum: []string{"y"}}}, wantErr: "at most one"},
		{name: "path traversal", workflow: "../{client}.yml", inputs: map[string]GitHubWorkflowInputConfig{"client": {Enum: []string{"x"}}}, wantErr: "file name"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := workflowTestConfig("")
			cfg.GitHub.Workflows[0].Workflow = tt.workflow
			cfg.GitHub.Workflows[0].Inputs = tt.inputs

			err := cfg.Validate()
			if tt.wantErr == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}
