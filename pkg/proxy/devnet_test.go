package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/proxy/handlers"
	"github.com/ethpandaops/panda/pkg/types"
)

func devnetTestConfig() ServerConfig {
	cfg := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeNone},
		DevnetServices: &DevnetServicesConfig{
			Services: []BaseDatasourceConfig{
				{Name: "spamoor", AllowedOrgs: []string{"ethpandaops:Core"}},
				{Name: "assertoor", AllowedOrgs: []string{AllowAllAuthenticated}},
			},
		},
	}
	cfg.ApplyDefaults()

	return cfg
}

func TestDevnetServicesConfigValidate(t *testing.T) {
	services := []BaseDatasourceConfig{{Name: "spamoor"}}
	identity := func(mutate func(*DevnetIdentityConfig)) *DevnetIdentityConfig {
		id := &DevnetIdentityConfig{
			TokenURL: "https://authentik.example/application/o/token/",
			ClientID: "devnet-relay",
		}
		if mutate != nil {
			mutate(id)
		}

		return id
	}

	tests := []struct {
		name    string
		cfg     DevnetServicesConfig
		wantErr string
	}{
		{"anonymous relay", DevnetServicesConfig{Services: services}, ""},
		{"identity", DevnetServicesConfig{Identity: identity(nil), Services: services}, ""},
		{"identity with provider", DevnetServicesConfig{Identity: identity(func(i *DevnetIdentityConfig) {
			i.AuthenticatoorProvider = "authentik"
		}), Services: services}, ""},
		{"relative token url", DevnetServicesConfig{Identity: identity(func(i *DevnetIdentityConfig) {
			i.TokenURL = "/application/o/token/"
		}), Services: services}, "token_url"},
		{"non-http token url", DevnetServicesConfig{Identity: identity(func(i *DevnetIdentityConfig) {
			i.TokenURL = "ftp://authentik.example/token"
		}), Services: services}, "token_url"},
		{"no client id", DevnetServicesConfig{Identity: identity(func(i *DevnetIdentityConfig) {
			i.ClientID = " "
		}), Services: services}, "client_id is required"},
		{"bad provider name", DevnetServicesConfig{Identity: identity(func(i *DevnetIdentityConfig) {
			i.AuthenticatoorProvider = "../auth"
		}), Services: services}, "authenticatoor_provider"},
		{"no services", DevnetServicesConfig{}, "must list at least one"},
		{"unknown service", DevnetServicesConfig{Services: []BaseDatasourceConfig{{Name: "dora"}}}, `"dora" is not one of`},
		{"duplicate service", DevnetServicesConfig{Services: []BaseDatasourceConfig{{Name: "spamoor"}, {Name: "spamoor"}}}, "duplicated"},
		{"bad suffix", DevnetServicesConfig{DomainSuffix: "evil.com/x", Services: services}, "not a DNS zone"},
		{"single-label suffix", DevnetServicesConfig{DomainSuffix: "io", Services: services}, "not a DNS zone"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.validate()
			if tt.wantErr == "" {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestDevnetServicesAloneIsAValidProxyConfig(t *testing.T) {
	cfg := devnetTestConfig()
	require.NoError(t, cfg.Validate())

	hc := cfg.ToDevnetHandlerConfig()
	require.NotNil(t, hc)
	assert.Equal(t, []string{"spamoor", "assertoor"}, hc.Services)
	assert.Equal(t, "ethpandaops.io", hc.ResolvedSuffix())
	assert.Nil(t, hc.Identity, "without identity the relay is anonymous")

	cfg.DevnetServices.Identity = &DevnetIdentityConfig{
		TokenURL:               "https://authentik.example/application/o/token/",
		ClientID:               "devnet-relay",
		AuthenticatoorProvider: "authentik",
	}
	require.NoError(t, cfg.Validate())
	assert.Equal(t, &handlers.DevnetIdentityConfig{
		TokenURL:               "https://authentik.example/application/o/token/",
		ClientID:               "devnet-relay",
		AuthenticatoorProvider: "authentik",
	}, cfg.ToDevnetHandlerConfig().Identity)
}

func TestAuthorizerGatesDevnetServiceFromPath(t *testing.T) {
	a := newTestAuthorizer(t, logrus.New(), devnetTestConfig())
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	mw := a.Middleware()(next)

	tests := []struct {
		name   string
		path   string
		header string
		groups []string
		want   int
	}{
		{"core member reaches spamoor", "/devnet/spamoor/dev-1/api/spammers", "spamoor", []string{"ethpandaops:Core"}, http.StatusTeapot},
		{"outsider denied spamoor", "/devnet/spamoor/dev-1/api/spammers", "spamoor", []string{"sigp"}, http.StatusForbidden},
		{"header cannot unlock another service", "/devnet/spamoor/dev-1/api/spammers", "assertoor", []string{"sigp"}, http.StatusForbidden},
		{"assertoor open to every authenticated user", "/devnet/assertoor/dev-1/api/v1/tests", "", []string{"sigp"}, http.StatusTeapot},
		{"a service that is not relayed is denied", "/devnet/ethnode/dev-1/api/x", "", []string{"ethpandaops:Core"}, http.StatusForbidden},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := requestWithProxyUser(http.MethodPost, tt.path, tt.groups)
			if tt.header != "" {
				req.Header.Set(handlers.DatasourceHeader, tt.header)
			}

			rec := httptest.NewRecorder()
			mw.ServeHTTP(rec, req)
			assert.Equal(t, tt.want, rec.Code)
		})
	}
}

func TestDevnetDatasourcesAdvertAndFilter(t *testing.T) {
	srv, err := newServer(logrus.New(), devnetTestConfig(), "http://proxy.test", "18081")
	require.NoError(t, err)

	infos := srv.DevnetDatasourceInfo()
	require.Len(t, infos, 2)
	assert.Equal(t, types.DatasourceInfo{
		Type: "devnet", Name: "spamoor", Metadata: map[string]string{"domain_suffix": "ethpandaops.io"},
	}, infos[0])

	names := func(groups []string) []string {
		req := requestWithProxyUser(http.MethodGet, "/datasources", groups)
		filtered := srv.authorizer.FilterDatasources(req.Context(), DatasourcesResponse{DevnetInfo: infos})

		out := make([]string, 0, len(filtered.DevnetInfo))
		for _, info := range filtered.DevnetInfo {
			out = append(out, info.Name)
		}

		return out
	}

	data, err := json.Marshal(DatasourcesResponse{DevnetInfo: infos})
	require.NoError(t, err)

	var decoded DatasourcesResponse
	require.NoError(t, json.Unmarshal(data, &decoded))
	assert.Equal(t, infos, decoded.DevnetInfo, "devnet services survive the wire")

	assert.Equal(t, []string{"spamoor", "assertoor"}, names([]string{"ethpandaops:Core"}))
	assert.Equal(t, []string{"assertoor"}, names([]string{"sigp"}), "restricted services are not advertised")
}

func TestAuthorizerDeniesDevnetServiceWithoutAllowedOrgs(t *testing.T) {
	cfg := devnetTestConfig()
	cfg.DevnetServices.Services = []BaseDatasourceConfig{{Name: "spamoor"}}
	mw := newTestAuthorizer(t, logrus.New(), cfg).Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))

	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, requestWithProxyUser(http.MethodGet, "/devnet/spamoor/dev-1/api/spammers", []string{"ethpandaops:Core"}))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

// TestDevnetServiceIsAFeatureForPolicies pins that a relayed service is the
// Cedar resource Feature::"<service>" (action use), so operators can grant it
// with authorization.policies instead of allowed_orgs.
func TestDevnetServiceIsAFeatureForPolicies(t *testing.T) {
	cfg := devnetTestConfig()
	cfg.DevnetServices.Services = []BaseDatasourceConfig{{Name: "spamoor"}}
	cfg.Authorization.Policies = `permit (principal in Group::"spammers", action == Action::"use", resource == Feature::"spamoor");`

	mw := newTestAuthorizer(t, logrus.New(), cfg).Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))

	for groups, want := range map[string]int{"spammers": http.StatusTeapot, "sigp": http.StatusForbidden} {
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, requestWithProxyUser(http.MethodPost, "/devnet/spamoor/dev-1/api/spammer/1/pause", []string{groups}))
		assert.Equal(t, want, rec.Code, groups)
	}
}

// TestDevnetRelayIsNotDelegable pins that an agent acting for a person cannot
// use the relay, whatever it was granted: the relay writes on devnets as the
// person.
func TestDevnetRelayIsNotDelegable(t *testing.T) {
	cfg := devnetTestConfig()
	cfg.DevnetServices.Services = []BaseDatasourceConfig{{Name: "spamoor", AllowedOrgs: []string{AllowAllAuthenticated}}}

	mw := newTestAuthorizer(t, logrus.New(), cfg).Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))

	agent := &AuthUser{Issuer: "https://issuer.example", Subject: "s", Username: "s", Groups: []string{"ethpandaops:Core"},
		Delegation: &Delegation{Client: "agent", Grant: "g", Permissions: DelegatedPermissions{
			AllData: true, Features: []string{"spamoor", FeatureEthNode, FeatureFaucet, FeatureUploads},
		}}}

	req := httptest.NewRequest(http.MethodGet, "/devnet/spamoor/dev-1/api/spammers", nil)
	req = req.WithContext(withAuthUser(req.Context(), agent))

	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	person := *agent
	person.Delegation = nil
	req = req.WithContext(withAuthUser(req.Context(), &person))

	rec = httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusTeapot, rec.Code, "the person themselves may use it")
}

// TestStripCallerCredentialsHandsTheTokenOnlyToTheRelay pins that the caller's
// verified bearer reaches the devnet handler in the request context, and no
// other route, while the Authorization header is stripped everywhere.
func TestStripCallerCredentialsHandsTheTokenOnlyToTheRelay(t *testing.T) {
	var seenHeader string

	var seenToken bool

	h := stripCallerCredentials(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seenHeader = r.Header.Get("Authorization")
		seenToken = handlers.CallerTokenInContext(r.Context())
	}))

	for path, want := range map[string]bool{
		"/devnet/spamoor/dev-1/api/spammers": true,
		"/prometheus/api/v1/query":           false,
		"/devnetx/spamoor/dev-1/api":         false,
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer caller-jwt")
		h.ServeHTTP(httptest.NewRecorder(), req)

		assert.Empty(t, seenHeader, path)
		assert.Equal(t, want, seenToken, path)
	}
}

func devnetTokenTestConfig(policies string) ServerConfig {
	cfg := devnetTestConfig()
	cfg.DevnetServices.Services = []BaseDatasourceConfig{{Name: "upgradoor"}}
	cfg.DevnetServices.Identity = &DevnetIdentityConfig{
		TokenURL: "https://authentik.example/application/o/token/",
		ClientID: "devnet-relay",
	}
	cfg.Authorization.Policies = policies

	return cfg
}

const (
	upgradoorCorePolicy = `@id("upgradoor-core")
permit (principal in Group::"example:Core", action == Action::"use", resource == Feature::"upgradoor");`
	devnetTokenCorePolicy = `@id("devnet-token-core")
permit (principal in Group::"example:Core", action == Action::"use", resource == Feature::"devnet-token");`
)

// TestDevnetTokenIsItsOwnFeature pins that minting a raw devnet token is
// Feature::"devnet-token", which only a policy on it grants: access to a
// relayed service, by policy or allowed_orgs, does not.
func TestDevnetTokenIsItsOwnFeature(t *testing.T) {
	tests := []struct {
		name     string
		cfg      ServerConfig
		groups   []string
		want     int
		policies []string
	}{
		{"upgradoor policy alone", devnetTokenTestConfig(upgradoorCorePolicy), []string{"example:Core"}, http.StatusForbidden, nil},
		{"devnet-token policy", devnetTokenTestConfig(upgradoorCorePolicy + "\n" + devnetTokenCorePolicy), []string{"example:Core"}, http.StatusTeapot, []string{"devnet-token-core"}},
		{"outside the policy's group", devnetTokenTestConfig(devnetTokenCorePolicy), []string{"sigp"}, http.StatusForbidden, nil},
		{"service open to everyone", func() ServerConfig {
			cfg := devnetTokenTestConfig("")
			cfg.DevnetServices.Services[0].AllowedOrgs = []string{AllowAllAuthenticated}

			return cfg
		}(), []string{"example:Core"}, http.StatusForbidden, nil},
		{"no identity exchange", func() ServerConfig {
			cfg := devnetTokenTestConfig(devnetTokenCorePolicy)
			cfg.DevnetServices.Identity = nil

			return cfg
		}(), []string{"example:Core"}, http.StatusForbidden, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newTestAuthorizer(t, logrus.New(), tt.cfg)
			mw := a.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))

			req := requestWithProxyUser(http.MethodPost, "/devnet/token/dev-1", tt.groups)
			req.Header.Set(handlers.DatasourceHeader, "upgradoor")

			ctx, decision := withAuthzDecision(req.Context())
			rec := httptest.NewRecorder()
			mw.ServeHTTP(rec, req.WithContext(ctx))

			assert.Equal(t, tt.want, rec.Code)
			assert.Equal(t, tt.policies, decision.Policies)

			if decision.Action != "" {
				assert.Equal(t, `Feature::"devnet-token"`, decision.Resource)
			}
		})
	}
}

func TestDevnetTokenIsNotDelegable(t *testing.T) {
	a := newTestAuthorizer(t, logrus.New(), devnetTokenTestConfig(devnetTokenCorePolicy))
	mw := a.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))

	agent := &AuthUser{Issuer: "https://issuer.example", Subject: "s", Username: "s", Groups: []string{"example:Core"},
		Delegation: &Delegation{Client: "agent", Grant: "g", Permissions: DelegatedPermissions{
			AllData: true, Features: []string{FeatureDevnetToken, "upgradoor", FeatureEthNode, FeatureFaucet, FeatureUploads},
		}}}

	req := httptest.NewRequest(http.MethodPost, "/devnet/token/dev-1", nil)
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req.WithContext(withAuthUser(req.Context(), agent)))
	assert.Equal(t, http.StatusForbidden, rec.Code)

	filtered := a.FilterDatasources(withAuthUser(req.Context(), agent), DatasourcesResponse{
		DevnetInfo: []types.DatasourceInfo{{Type: "devnet", Name: handlers.DevnetTokenRoute}},
	})
	assert.Empty(t, filtered.DevnetInfo, "agents are not told they could mint")

	person := *agent
	person.Delegation = nil

	rec = httptest.NewRecorder()
	mw.ServeHTTP(rec, req.WithContext(withAuthUser(req.Context(), &person)))
	assert.Equal(t, http.StatusTeapot, rec.Code, "the person themselves may mint")
}

func TestDevnetTokenIsAdvertisedOnlyToThoseWhoMayMint(t *testing.T) {
	cfg := devnetTokenTestConfig(upgradoorCorePolicy + "\n" + devnetTokenCorePolicy)
	srv, err := newServer(logrus.New(), cfg, "http://proxy.test", "18081")
	require.NoError(t, err)

	infos := srv.DevnetDatasourceInfo()
	require.Len(t, infos, 2)
	assert.Equal(t, handlers.DevnetTokenRoute, infos[1].Name)
	assert.Equal(t, map[string]string{"domain_suffix": "ethpandaops.io"}, infos[1].Metadata)

	names := func(groups []string) []string {
		req := requestWithProxyUser(http.MethodGet, "/datasources", groups)

		var out []string
		for _, info := range srv.authorizer.FilterDatasources(req.Context(), DatasourcesResponse{DevnetInfo: infos}).DevnetInfo {
			out = append(out, info.Name)
		}

		return out
	}

	assert.Equal(t, []string{"upgradoor", handlers.DevnetTokenRoute}, names([]string{"example:Core"}))
	assert.Empty(t, names([]string{"sigp"}))

	cfg.DevnetServices.Identity = nil
	srv, err = newServer(logrus.New(), cfg, "http://proxy.test", "18081")
	require.NoError(t, err)
	assert.Len(t, srv.DevnetDatasourceInfo(), 1, "without an identity exchange nothing can be minted")
}

// TestDevnetTokenAuditEntryCarriesNoToken pins that every mint attempt is
// audited with its authorization decision, and that the minted token stays
// out of the entry even with response bodies logged.
func TestDevnetTokenAuditEntryCarriesNoToken(t *testing.T) {
	const minted = `{"token":"eyJ.minted.jwt","user":"alice@example.com","expires_at":"2026-12-17T13:00:00Z"}`

	log, hook := test.NewNullLogger()
	auditor := NewAuditor(log, AuditConfig{Enabled: true, LogResponseBody: true})
	a := newTestAuthorizer(t, logrus.New(), devnetTokenTestConfig(upgradoorCorePolicy+"\n"+devnetTokenCorePolicy))

	h := auditor.Middleware()(a.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := handlers.ParseDevnetTokenPath(r.URL.Path); ok {
			_, _ = w.Write([]byte(minted))

			return
		}

		_, _ = w.Write([]byte(`{"rollouts":[]}`))
	})))

	for _, tc := range []struct {
		groups  []string
		status  int
		allowed bool
	}{
		{[]string{"example:Core"}, http.StatusOK, true},
		{[]string{"sigp"}, http.StatusForbidden, false},
	} {
		hook.Reset()

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, requestWithProxyUser(http.MethodPost, "/devnet/token/dev-1", tc.groups))
		require.Equal(t, tc.status, rec.Code)

		entry := lastAuditEntry(t, hook)
		assert.Equal(t, "/devnet/token/dev-1", entry.Data["path"])
		assert.Equal(t, tc.status, entry.Data["status"])
		assert.Equal(t, "testuser", entry.Data["username"])
		assert.Equal(t, tc.groups, entry.Data["groups"])
		assert.Equal(t, tc.allowed, entry.Data["authz_allowed"])
		assert.Equal(t, `Feature::"devnet-token"`, entry.Data["authz_resource"])
		assert.NotContains(t, entry.Data, "response_body")

		if tc.allowed {
			assert.Equal(t, []string{"devnet-token-core"}, entry.Data["authz_policies"])
		}

		for _, e := range hook.AllEntries() {
			line, err := e.String()
			require.NoError(t, err)
			assert.NotContains(t, line, "eyJ.minted.jwt")
		}
	}

	hook.Reset()
	h.ServeHTTP(httptest.NewRecorder(), requestWithProxyUser(http.MethodGet, "/devnet/upgradoor/dev-1/api/v1/rollouts", []string{"example:Core"}))
	assert.Equal(t, `{"rollouts":[]}`, lastAuditEntry(t, hook).Data["response_body"], "relayed responses are still logged")
}

// TestDevnetTokenNeedsAVerifiedCaller pins that a proxy without
// authentication, which restricts nothing else, still mints no token: the
// bearer it would exchange was never verified.
func TestDevnetTokenNeedsAVerifiedCaller(t *testing.T) {
	cfg := devnetTokenTestConfig("")
	cfg.Auth = AuthConfig{Mode: AuthModeNone}
	mw := newTestAuthorizer(t, logrus.New(), cfg).Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))

	for path, want := range map[string]int{
		"/devnet/token/dev-1":                     http.StatusForbidden,
		"/devnet/upgradoor/dev-1/api/v1/rollouts": http.StatusTeapot,
	} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("Authorization", "Bearer unverified")

		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		assert.Equal(t, want, rec.Code, path)
	}

	filtered := newTestAuthorizer(t, logrus.New(), cfg).FilterDatasources(httptest.NewRequest(http.MethodGet, "/datasources", nil).Context(),
		DatasourcesResponse{DevnetInfo: []types.DatasourceInfo{{Type: "devnet", Name: "upgradoor"}, {Type: "devnet", Name: handlers.DevnetTokenRoute}}})
	assert.Equal(t, []types.DatasourceInfo{{Type: "devnet", Name: "upgradoor"}}, filtered.DevnetInfo, "nor is it advertised")
}
