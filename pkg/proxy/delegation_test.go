package proxy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cedar-policy/cedar-go"
	xast "github.com/cedar-policy/cedar-go/x/exp/ast"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

type delegationSigner struct {
	key    *ecdsa.PrivateKey
	server *httptest.Server
}

func newDelegationSigner(t *testing.T) *delegationSigner {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	jwks := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "delegation", Algorithm: "ES256", Use: "sig"}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jwks)
	}))
	t.Cleanup(server.Close)

	return &delegationSigner{key: key, server: server}
}

func (s *delegationSigner) sign(t *testing.T, claims jwt.Claims) string {
	t.Helper()

	token := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	token.Header["kid"] = "delegation"

	signed, err := token.SignedString(s.key)
	require.NoError(t, err)

	return signed
}

func validDelegationClaims(rawToken, subject string) DelegationClaims {
	now := time.Now()

	return DelegationClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "https://hosted.example",
			Subject:   subject,
			Audience:  jwt.ClaimStrings{"panda-proxy"},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute)),
		},
		TokenHash: TokenHash(rawToken),
		ClientID:  "https://agent.example/client.json",
		GrantID:   "grant-1",
		Permissions: DelegatedPermissions{
			Datasources: []string{"clickhouse/xatu"},
			Workflows:   []string{"wf-a"},
			Features:    []string{FeatureFaucet},
		},
	}
}

func delegationClaimsWithPerm(t *testing.T, claims DelegationClaims, perm any) jwt.MapClaims {
	t.Helper()

	encoded, err := json.Marshal(claims)
	require.NoError(t, err)

	var raw jwt.MapClaims
	require.NoError(t, json.Unmarshal(encoded, &raw))

	raw["perm"] = perm

	return raw
}

func TestOIDCAuthenticatorDelegation(t *testing.T) {
	t.Parallel()

	idp, idpKey, _ := newTestOIDCProvider(t)
	signer := newDelegationSigner(t)
	otherSigner := newDelegationSigner(t)

	authenticator, err := NewOIDCAuthenticator(logrus.New(), OIDCAuthenticatorConfig{Issuers: []OIDCIssuerConfig{
		{IssuerURL: idp.URL, ClientID: "panda-proxy"},
		{IssuerURL: idp.URL, ClientID: "panda-hosted", Delegation: &DelegationConfig{
			Issuer: "https://hosted.example", JWKSURL: signer.server.URL, Audience: "panda-proxy",
		}},
	}})
	require.NoError(t, err)
	require.NoError(t, authenticator.Start(context.Background()))

	userToken := func(audience, jti string) string {
		return signedRSATokenWithClaims(t, idpKey, idp.URL, jwt.MapClaims{"aud": []string{audience}, "sub": "subject-1", "jti": jti})
	}
	hostedToken := userToken("panda-hosted", "a")
	otherHostedToken := userToken("panda-hosted", "b")
	cliToken := userToken("panda-proxy", "c")

	valid := func(token, subject string) func() jwt.Claims {
		return func() jwt.Claims { return validDelegationClaims(token, subject) }
	}
	expired := func() jwt.Claims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.IssuedAt = jwt.NewNumericDate(time.Now().Add(-2 * time.Minute))
		claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
		return claims
	}
	longLived := func() jwt.Claims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(time.Hour))
		return claims
	}
	wrongAudience := func() jwt.Claims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.Audience = jwt.ClaimStrings{"other-proxy"}
		return claims
	}
	issuedInFuture := func() jwt.Claims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.IssuedAt = jwt.NewNumericDate(time.Now().Add(time.Hour))
		claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(time.Hour + time.Minute))
		return claims
	}
	notYetValid := func() jwt.Claims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.NotBefore = jwt.NewNumericDate(time.Now().Add(2 * time.Minute))
		return claims
	}
	expiresBeforeIssued := func() jwt.Claims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.IssuedAt = jwt.NewNumericDate(time.Now().Add(20 * time.Second))
		claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(10 * time.Second))
		return claims
	}
	slightlyAhead := func() jwt.Claims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.IssuedAt = jwt.NewNumericDate(time.Now().Add(5 * time.Second))
		claims.NotBefore = claims.IssuedAt
		return claims
	}

	withPerm := func(perm any) func() jwt.Claims {
		return func() jwt.Claims {
			return delegationClaimsWithPerm(t, validDelegationClaims(hostedToken, "subject-1"), perm)
		}
	}

	unknownPerm := DelegatedPermissions{
		Datasources: []string{"clickhouse/missing", "xatu"},
		Workflows:   []string{"missing"},
		Features:    []string{"github", "teleport"},
	}

	granted := validDelegationClaims(hostedToken, "subject-1").Permissions

	tests := []struct {
		name       string
		token      string
		claims     func() jwt.Claims
		signer     *delegationSigner
		wantStatus int
		wantPerm   *DelegatedPermissions
	}{
		{name: "valid assertion", token: hostedToken, claims: valid(hostedToken, "subject-1"), wantStatus: http.StatusNoContent, wantPerm: &granted},
		{name: "missing assertion", token: hostedToken, wantStatus: http.StatusUnauthorized},
		{name: "assertion bound to another token", token: hostedToken, claims: valid(otherHostedToken, "subject-1"), wantStatus: http.StatusUnauthorized},
		{name: "assertion for another subject", token: hostedToken, claims: valid(hostedToken, "subject-2"), wantStatus: http.StatusUnauthorized},
		{name: "expired assertion", token: hostedToken, claims: expired, wantStatus: http.StatusUnauthorized},
		{name: "assertion valid for too long", token: hostedToken, claims: longLived, wantStatus: http.StatusUnauthorized},
		{name: "assertion for another audience", token: hostedToken, claims: wrongAudience, wantStatus: http.StatusUnauthorized},
		{name: "assertion issued in the future", token: hostedToken, claims: issuedInFuture, wantStatus: http.StatusUnauthorized},
		{name: "assertion not yet valid", token: hostedToken, claims: notYetValid, wantStatus: http.StatusUnauthorized},
		{name: "assertion expiring before it is issued", token: hostedToken, claims: expiresBeforeIssued, wantStatus: http.StatusUnauthorized},
		{name: "assertion issued within the clock skew", token: hostedToken, claims: slightlyAhead, wantStatus: http.StatusNoContent, wantPerm: &granted},
		{name: "assertion from an untrusted signer", token: hostedToken, claims: valid(hostedToken, "subject-1"), signer: otherSigner, wantStatus: http.StatusUnauthorized},
		{name: "first-party token ignores an assertion", token: cliToken, claims: valid(cliToken, "subject-1"), wantStatus: http.StatusNoContent},
		{name: "assertion without permissions", token: hostedToken, claims: withPerm(nil), wantStatus: http.StatusNoContent, wantPerm: &DelegatedPermissions{}},
		{name: "assertion with unknown entries", token: hostedToken, claims: withPerm(unknownPerm), wantStatus: http.StatusNoContent, wantPerm: &unknownPerm},
		{name: "permissions that are not an object", token: hostedToken, claims: withPerm("all"), wantStatus: http.StatusUnauthorized},
		{name: "datasources that are not a list", token: hostedToken, claims: withPerm(map[string]any{"datasources": "clickhouse/xatu"}), wantStatus: http.StatusUnauthorized},
		{name: "all_data that is not a boolean", token: hostedToken, claims: withPerm(map[string]any{"all_data": "yes"}), wantStatus: http.StatusUnauthorized},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var got *AuthUser
			handler := authenticator.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = GetAuthUser(r.Context())
				w.WriteHeader(http.StatusNoContent)
			}))

			req := httptest.NewRequest(http.MethodGet, "/datasources", nil)
			req.Header.Set("Authorization", "Bearer "+tt.token)
			if tt.claims != nil {
				assertionSigner := signer
				if tt.signer != nil {
					assertionSigner = tt.signer
				}
				req.Header.Set(DelegationHeader, assertionSigner.sign(t, tt.claims()))
			}

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			require.Equal(t, tt.wantStatus, rec.Code)
			if tt.wantStatus != http.StatusNoContent {
				return
			}

			if tt.wantPerm == nil {
				assert.Nil(t, got.Delegation)
				return
			}

			require.NotNil(t, got.Delegation)
			assert.Equal(t, *tt.wantPerm, got.Delegation.Permissions)
			assert.Equal(t, "grant-1", got.Delegation.Grant)
		})
	}
}

func TestDelegationCapsAuthorization(t *testing.T) {
	t.Parallel()

	everyone := []string{AllowAllAuthenticated}
	core := []string{"core"}
	clickhouse := func(name string, allowedOrgs []string) ClickHouseClusterConfig {
		return ClickHouseClusterConfig{BaseDatasourceConfig: BaseDatasourceConfig{Name: name, AllowedOrgs: allowedOrgs}, Host: "example.com", Port: 8123, Username: "u", Password: "p"}
	}
	split := clickhouse("split", nil)
	split.Variants = []ClickHouseClusterVariantConfig{
		{Name: "internal", AllowedOrgs: core, Host: "internal.example.com", Username: "u", Password: "p"},
		{Name: "public", AllowedOrgs: everyone, Host: "public.example.com", Username: "u", Password: "p"},
	}

	cfg := ServerConfig{
		Auth:       AuthConfig{Mode: AuthModeOIDC},
		ClickHouse: []ClickHouseClusterConfig{clickhouse("xatu", everyone), clickhouse("raw", core), split},
		Prometheus: []PrometheusInstanceConfig{{BaseDatasourceConfig: BaseDatasourceConfig{Name: "metrics", AllowedOrgs: everyone}, URL: "http://example.com"}},
		EthNode:    &EthNodeInstanceConfig{BaseDatasourceConfig: BaseDatasourceConfig{AllowedOrgs: everyone}},
		Faucet:     &FaucetInstanceConfig{Username: "u", Password: "p", AllowedOrgs: core},
		Uploads:    &UploadsConfig{AllowedOrgs: core},
		GitHub: &GitHubAPIConfig{
			Token: "t", AllowedOrgs: core,
			Workflows: []GitHubWorkflowConfig{
				{ID: "wf-a", Repository: "org/repo", Workflow: "a.yaml", Ref: "main"},
				{ID: "wf-b", Repository: "org/repo", Workflow: "b.yaml", Ref: "main"},
			},
		},
		Authorization: AuthorizationConfig{Policies: `
			@id("core-workflows")
			permit (principal in Group::"core", action in [Action::"dispatch", Action::"read"], resource is Workflow);

			@id("no-xatu-for-2")
			forbid (principal == User::"github:2", action, resource == Datasource::"clickhouse/xatu");
		`},
	}

	a := newTestAuthorizer(t, logrus.New(), cfg)

	type caller struct {
		id     string
		groups []string
		perm   *DelegatedPermissions
	}

	checks := []struct {
		name string
		run  func(ctx context.Context) bool
	}{
		{"query clickhouse/xatu", func(ctx context.Context) bool { return a.isAllowed(ctx, "clickhouse", "xatu") }},
		{"query clickhouse/raw", func(ctx context.Context) bool { return a.isAllowed(ctx, "clickhouse", "raw") }},
		{"query clickhouse/split", func(ctx context.Context) bool { return a.isAllowed(ctx, "clickhouse", "split") }},
		{"query prometheus/metrics", func(ctx context.Context) bool { return a.isAllowed(ctx, "prometheus", "metrics") }},
		{"node read", func(ctx context.Context) bool { return a.isAllowed(withNodeRead(ctx), "ethnode", "") }},
		{"node write", func(ctx context.Context) bool { return a.isAllowed(ctx, "ethnode", "") }},
		{"ethnode listed", func(ctx context.Context) bool {
			return a.FilterDatasources(ctx, DatasourcesResponse{EthNodeAvailable: true}).EthNodeAvailable
		}},
		{"faucet", func(ctx context.Context) bool { return a.isAllowed(ctx, "faucet", "") }},
		{"uploads", func(ctx context.Context) bool { return a.isAllowed(ctx, "uploads", "") }},
		{"github", func(ctx context.Context) bool { return a.isAllowed(ctx, "github", "") }},
		{"dispatch wf-a", func(ctx context.Context) bool { return a.AuthorizeWorkflow(ctx, "dispatch", "wf-a", false) }},
		{"read wf-a", func(ctx context.Context) bool { return a.AuthorizeWorkflow(ctx, "read", "wf-a", false) }},
		{"dispatch wf-b", func(ctx context.Context) bool { return a.AuthorizeWorkflow(ctx, "dispatch", "wf-b", false) }},
		{"read wf-b", func(ctx context.Context) bool { return a.AuthorizeWorkflow(ctx, "read", "wf-b", false) }},
	}

	everything := &DelegatedPermissions{
		AllData:     true,
		Datasources: []string{"clickhouse/xatu", "clickhouse/raw", "clickhouse/split", "prometheus/metrics"},
		Workflows:   []string{"wf-a", "wf-b"},
		Features:    []string{FeatureEthNode, FeatureFaucet, FeatureUploads, "github"},
	}
	allChecks := make([]string, 0, len(checks))
	for _, check := range checks {
		allChecks = append(allChecks, check.name)
	}
	except := func(excluded ...string) []string {
		var names []string
		for _, name := range allChecks {
			if !slices.Contains(excluded, name) {
				names = append(names, name)
			}
		}

		return names
	}

	tests := map[string]struct {
		caller caller
		want   []string
	}{
		"core person without delegation":  {caller: caller{groups: core}, want: allChecks},
		"core agent with nothing granted": {caller: caller{groups: core, perm: &DelegatedPermissions{}}},
		"core agent granted one datasource": {
			caller: caller{groups: core, perm: &DelegatedPermissions{Datasources: []string{"clickhouse/xatu"}}},
			want:   []string{"query clickhouse/xatu"},
		},
		"core agent granted a datasource with variants": {
			caller: caller{groups: core, perm: &DelegatedPermissions{Datasources: []string{"clickhouse/split"}}},
			want:   []string{"query clickhouse/split"},
		},
		"core agent granted all data": {
			caller: caller{groups: core, perm: &DelegatedPermissions{AllData: true}},
			want:   []string{"query clickhouse/xatu", "query clickhouse/raw", "query clickhouse/split", "query prometheus/metrics", "node read", "ethnode listed"},
		},
		"core agent granted one workflow": {
			caller: caller{groups: core, perm: &DelegatedPermissions{Workflows: []string{"wf-a"}}},
			want:   []string{"dispatch wf-a", "read wf-a"},
		},
		"core agent granted the faucet": {
			caller: caller{groups: core, perm: &DelegatedPermissions{Features: []string{FeatureFaucet}}},
			want:   []string{"faucet"},
		},
		"core agent granted uploads": {
			caller: caller{groups: core, perm: &DelegatedPermissions{Features: []string{FeatureUploads}}},
			want:   []string{"uploads"},
		},
		"core agent granted ethnode": {
			caller: caller{groups: core, perm: &DelegatedPermissions{Features: []string{FeatureEthNode}}},
			want:   []string{"node read", "ethnode listed"},
		},
		"core agent granted everything": {
			caller: caller{groups: core, perm: everything},
			want:   except("node write", "github"),
		},
		"core agent granted unknown entries": {
			caller: caller{groups: core, perm: &DelegatedPermissions{
				Datasources: []string{"clickhouse/missing", "loki/xatu", "xatu", "clickhouse/split#public", "ethnode/", "/xatu"},
				Workflows:   []string{"wf-c", "org/repo"},
				Features:    []string{"github", "teleport", "Faucet"},
			}},
		},
		"member agent granted everything": {
			caller: caller{groups: []string{"members"}, perm: everything},
			want:   []string{"query clickhouse/xatu", "query clickhouse/split", "query prometheus/metrics", "node read", "ethnode listed"},
		},
		"person's own forbid without delegation": {
			caller: caller{id: "github:2", groups: core},
			want:   except("query clickhouse/xatu"),
		},
		"person's own forbid wins over a grant": {
			caller: caller{id: "github:2", groups: core, perm: &DelegatedPermissions{Datasources: []string{"clickhouse/xatu"}}},
		},
		"person's own forbid wins over all data": {
			caller: caller{id: "github:2", groups: core, perm: &DelegatedPermissions{AllData: true}},
			want:   []string{"query clickhouse/raw", "query clickhouse/split", "query prometheus/metrics", "node read", "ethnode listed"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			id := tt.caller.id
			if id == "" {
				id = "github:1"
			}

			user := &AuthUser{Issuer: "https://issuer.example", Subject: "s", Username: "s", Groups: tt.caller.groups, PrincipalType: PrincipalTypeUser, PrincipalID: id}
			if tt.caller.perm != nil {
				user.Delegation = &Delegation{Client: "agent", Grant: "g", Permissions: *tt.caller.perm}
			}

			ctx := withAuthUser(context.Background(), user)

			var allowed []string
			for _, check := range checks {
				if check.run(ctx) {
					allowed = append(allowed, check.name)
				}
			}

			assert.Equal(t, tt.want, allowed)
		})
	}
}

func TestDelegationLimitsNodeRequestsToReads(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		Auth:    AuthConfig{Mode: AuthModeOIDC},
		EthNode: &EthNodeInstanceConfig{BaseDatasourceConfig: BaseDatasourceConfig{AllowedOrgs: []string{AllowAllAuthenticated}}},
	}

	a := newTestAuthorizer(t, logrus.New(), cfg)

	user := func(perm *DelegatedPermissions) *AuthUser {
		user := &AuthUser{Issuer: "https://issuer.example", Subject: "s", Username: "s", PrincipalType: PrincipalTypeUser, PrincipalID: "github:1"}
		if perm != nil {
			user.Delegation = &Delegation{Client: "agent", Grant: "g", Permissions: *perm}
		}

		return user
	}

	const execution = "/execution/mainnet/lb/"

	tests := []struct {
		name, method, path, body string
		header                   http.Header
		wantRead                 bool
		wantBody                 string
	}{
		{name: "beacon GET", method: http.MethodGet, path: "/beacon/mainnet/lb/eth/v1/node/syncing", wantRead: true},
		{name: "beacon HEAD", method: http.MethodHead, path: "/beacon/mainnet/lb/eth/v1/node/health", wantRead: true},
		{name: "beacon POST", method: http.MethodPost, path: "/beacon/mainnet/lb/eth/v1/beacon/pool/attestations", body: `[]`},
		{name: "read call", method: http.MethodPost, path: execution, body: `{"jsonrpc":"2.0","id":1,"method":"eth_blockNumber","params":[]}`, wantRead: true, wantBody: `{"id":1,"jsonrpc":"2.0","method":"eth_blockNumber","params":[]}`},
		{name: "read batch", method: http.MethodPost, path: execution, body: `[{"id":1,"method":"eth_chainId"},{"id":2,"method":"eth_call","params":[{},"latest"]}]`, wantRead: true},
		{name: "send transaction", method: http.MethodPost, path: execution, body: `{"id":1,"method":"eth_sendRawTransaction","params":["0x00"]}`},
		{name: "admin call", method: http.MethodPost, path: execution, body: `{"id":1,"method":"admin_addPeer","params":["enode://x"]}`},
		{name: "batch hiding a write", method: http.MethodPost, path: execution, body: `[{"id":1,"method":"eth_chainId"},{"id":2,"method":"eth_sendRawTransaction"}]`},
		{name: "empty batch", method: http.MethodPost, path: execution, body: `[]`},
		{name: "case-folded method key", method: http.MethodPost, path: execution, body: `{"id":1,"method":"eth_chainId","METHOD":"eth_sendRawTransaction"}`},
		{name: "duplicate method key", method: http.MethodPost, path: execution, body: `{"id":1,"method":"eth_sendRawTransaction","method":"eth_chainId"}`, wantRead: true, wantBody: `{"id":1,"method":"eth_chainId"}`},
		{name: "malformed body", method: http.MethodPost, path: execution, body: `{"method":"eth_chainId"`},
		{name: "compressed body", method: http.MethodPost, path: execution, body: `{"id":1,"method":"eth_chainId"}`, header: http.Header{"Content-Encoding": {"gzip"}}},
		{name: "execution GET", method: http.MethodGet, path: execution},
		{name: "websocket upgrade", method: http.MethodGet, path: "/beacon/mainnet/lb/", header: http.Header{"Upgrade": {"websocket"}, "Connection": {"Upgrade"}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for _, caller := range []struct {
				user *AuthUser
				want bool
			}{
				{user: user(nil), want: true},
				{user: user(&DelegatedPermissions{AllData: true, Features: []string{FeatureEthNode, FeatureFaucet, FeatureUploads}}), want: tt.wantRead},
			} {
				var forwarded string
				var reached bool
				handler := a.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					reached = true
					body, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					forwarded = string(body)
					w.WriteHeader(http.StatusNoContent)
				}))

				req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
				for key, values := range tt.header {
					req.Header[key] = values
				}
				req = req.WithContext(withAuthUser(req.Context(), caller.user))

				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)

				assert.Equal(t, caller.want, reached, "delegated=%t", caller.user.Delegation != nil)
				if !reached {
					assert.Equal(t, http.StatusForbidden, rec.Code)
					continue
				}

				switch {
				case tt.wantBody != "":
					assert.Equal(t, tt.wantBody, forwarded)
				case tt.wantRead && tt.body != "":
					assert.JSONEq(t, tt.body, forwarded)
				default:
					assert.Equal(t, tt.body, forwarded)
				}
			}
		})
	}
}

func TestAuthorizationPoliciesDelegationContext(t *testing.T) {
	t.Parallel()

	_, err := ParsePolicies(`
		@id("agents-public-only")
		forbid (principal, action == Action::"query", resource == Datasource::"clickhouse/raw#internal")
		when { context.delegated && !context.allData };

		@id("agents-name-each-workflow")
		forbid (principal, action == Action::"dispatch", resource)
		when { context.delegated && !context.workflows.contains(resource) };

		@id("agents-uploads-without-data")
		forbid (principal, action == Action::"use", resource == Feature::"uploads")
		when { context.delegated && context.features.contains(Feature::"uploads") && context.datasources.contains(Datasource::"clickhouse/raw") };
	`)
	require.NoError(t, err)

	_, err = ParsePolicies(`permit (principal, action, resource) when { context.scopes.contains("panda:read") };`)
	require.ErrorContains(t, err, "scopes")

	_, err = ParsePolicies(`@id("panda:mine") permit (principal, action, resource);`)
	require.ErrorContains(t, err, "reserved for built-in policies")

	builtin, err := cedar.NewPolicySetFromBytes("builtin", []byte(delegationPolicy))
	require.NoError(t, err)

	for id, policy := range builtin.All() {
		require.NoError(t, policyValidator.Policy(string(id), (*xast.Policy)(policy.AST())))
	}
}

func TestDelegationContextNarrowsVariants(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeOIDC},
		ClickHouse: []ClickHouseClusterConfig{{
			BaseDatasourceConfig: BaseDatasourceConfig{Name: "raw"},
			Variants: []ClickHouseClusterVariantConfig{
				{Name: "internal", AllowedOrgs: []string{"core"}, Host: "internal.example.com", Username: "u", Password: "p"},
				{Name: "public", AllowedOrgs: []string{AllowAllAuthenticated}, Host: "public.example.com", Username: "u", Password: "p"},
			},
		}},
		Authorization: AuthorizationConfig{Policies: `
			@id("agents-public-only")
			forbid (principal, action == Action::"query", resource == Datasource::"clickhouse/raw#internal")
			when { context.delegated && !context.allData };
		`},
	}

	a := newTestAuthorizer(t, logrus.New(), cfg)

	for _, tt := range []struct {
		name  string
		perm  *DelegatedPermissions
		route string
	}{
		{name: "person", route: datasourceVariantRouteName("raw", 0)},
		{name: "agent granted all data", perm: &DelegatedPermissions{AllData: true}, route: datasourceVariantRouteName("raw", 0)},
		{name: "agent granted the datasource", perm: &DelegatedPermissions{Datasources: []string{"clickhouse/raw"}}, route: datasourceVariantRouteName("raw", 1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			user := &AuthUser{Issuer: "https://issuer.example", Subject: "s", Username: "s", Groups: []string{"core"}, PrincipalType: PrincipalTypeUser, PrincipalID: "github:1"}
			if tt.perm != nil {
				user.Delegation = &Delegation{Client: "agent", Grant: "g", Permissions: *tt.perm}
			}

			route, ok := a.routeName(withAuthUser(context.Background(), user), "clickhouse", "raw")
			require.True(t, ok)
			assert.Equal(t, tt.route, route)
		})
	}
}

func TestOIDCAuthenticatorRejectsAmbiguousClientProfiles(t *testing.T) {
	t.Parallel()

	idp, idpKey, _ := newTestOIDCProvider(t)
	signer := newDelegationSigner(t)

	direct := OIDCIssuerConfig{IssuerURL: idp.URL, ClientID: "panda-proxy"}
	delegated := OIDCIssuerConfig{IssuerURL: idp.URL, ClientID: "panda-hosted", Delegation: &DelegationConfig{
		Issuer: "https://hosted.example", JWKSURL: signer.server.URL, Audience: "panda-proxy",
	}}

	orders := map[string][]OIDCIssuerConfig{
		"direct first":    {direct, delegated},
		"delegated first": {delegated, direct},
	}

	bothAudiences := []string{"panda-proxy", "panda-hosted"}
	granted := validDelegationClaims("", "").Permissions

	tests := []struct {
		name       string
		claims     jwt.MapClaims
		assertion  bool
		wantStatus int
		wantPerm   *DelegatedPermissions
	}{
		{name: "both audiences without azp", claims: jwt.MapClaims{"aud": bothAudiences}, wantStatus: http.StatusUnauthorized},
		{name: "both audiences without azp and with an assertion", claims: jwt.MapClaims{"aud": bothAudiences}, assertion: true, wantStatus: http.StatusUnauthorized},
		{name: "both audiences, azp names the delegated client", claims: jwt.MapClaims{"aud": bothAudiences, "azp": "panda-hosted"}, assertion: true, wantStatus: http.StatusNoContent, wantPerm: &granted},
		{name: "both audiences, azp names the delegated client, no assertion", claims: jwt.MapClaims{"aud": bothAudiences, "azp": "panda-hosted"}, wantStatus: http.StatusUnauthorized},
		{name: "both audiences, azp names the direct client", claims: jwt.MapClaims{"aud": bothAudiences, "azp": "panda-proxy"}, wantStatus: http.StatusNoContent},
		{name: "azp names another client", claims: jwt.MapClaims{"aud": []string{"panda-proxy"}, "azp": "other"}, wantStatus: http.StatusUnauthorized},
		{name: "client_id names another client", claims: jwt.MapClaims{"aud": []string{"panda-proxy"}, "client_id": "other"}, wantStatus: http.StatusUnauthorized},
		{name: "client_id names the client", claims: jwt.MapClaims{"aud": []string{"panda-proxy"}, "client_id": "panda-proxy"}, wantStatus: http.StatusNoContent},
	}

	for order, issuers := range orders {
		authenticator, err := NewOIDCAuthenticator(logrus.New(), OIDCAuthenticatorConfig{Issuers: issuers})
		require.NoError(t, err)
		require.NoError(t, authenticator.Start(context.Background()))

		for _, tt := range tests {
			t.Run(order+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				var got *AuthUser
				handler := authenticator.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					got = GetAuthUser(r.Context())
					w.WriteHeader(http.StatusNoContent)
				}))

				token := signedRSATokenWithClaims(t, idpKey, idp.URL, tt.claims)
				req := httptest.NewRequest(http.MethodGet, "/datasources", nil)
				req.Header.Set("Authorization", "Bearer "+token)
				if tt.assertion {
					req.Header.Set(DelegationHeader, signer.sign(t, validDelegationClaims(token, "subject-1")))
				}

				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)

				require.Equal(t, tt.wantStatus, rec.Code, rec.Body.String())
				if tt.wantStatus != http.StatusNoContent {
					return
				}

				if tt.wantPerm == nil {
					assert.Nil(t, got.Delegation)
					return
				}

				require.NotNil(t, got.Delegation)
				assert.Equal(t, *tt.wantPerm, got.Delegation.Permissions)
			})
		}
	}
}

func TestOIDCAuthenticatorRejectsDuplicateClientProfiles(t *testing.T) {
	t.Parallel()

	_, err := NewOIDCAuthenticator(logrus.New(), OIDCAuthenticatorConfig{Issuers: []OIDCIssuerConfig{
		{IssuerURL: "https://idp.example", ClientID: "panda-proxy"},
		{IssuerURL: "https://idp.example", ClientID: " panda-proxy ", Delegation: &DelegationConfig{
			Issuer: "https://hosted.example", JWKSURL: "https://hosted.example/keys", Audience: "panda-proxy",
		}},
	}})
	require.ErrorContains(t, err, "configured more than once")
}

func TestDelegatedReadReachesOnlyDatasourceReadEndpoints(t *testing.T) {
	t.Parallel()

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(backend.Close)

	everyone := BaseDatasourceConfig{AllowedOrgs: []string{AllowAllAuthenticated}}
	metrics, logs := everyone, everyone
	metrics.Name, logs.Name = "metrics", "logs"

	cfg := ServerConfig{
		Auth:       AuthConfig{Mode: AuthModeNone},
		Prometheus: []PrometheusInstanceConfig{{BaseDatasourceConfig: metrics, URL: backend.URL}},
		Loki:       []LokiInstanceConfig{{BaseDatasourceConfig: logs, URL: backend.URL}},
	}
	cfg.ApplyDefaults()

	srv, err := newServer(logrus.New(), cfg, "http://proxy.test", "18081")
	require.NoError(t, err)

	agent := &AuthUser{Issuer: "https://issuer.example", Subject: "s", Username: "s", Delegation: &Delegation{Client: "agent", Grant: "g", Permissions: DelegatedPermissions{
		Datasources: []string{"prometheus/metrics", "loki/logs"},
	}}}

	for _, tt := range []struct {
		method, path, datasource string
		want                     int
	}{
		{method: http.MethodGet, path: "/prometheus/api/v1/query?query=up", datasource: "metrics", want: http.StatusOK},
		{method: http.MethodPost, path: "/prometheus/api/v1/write", datasource: "metrics", want: http.StatusForbidden},
		{method: http.MethodPost, path: "/prometheus/api/v1/admin/tsdb/delete_series", datasource: "metrics", want: http.StatusForbidden},
		{method: http.MethodGet, path: "/loki/loki/api/v1/query_range?query=x", datasource: "logs", want: http.StatusOK},
		{method: http.MethodPost, path: "/loki/loki/api/v1/push", datasource: "logs", want: http.StatusForbidden},
		{method: http.MethodGet, path: "/loki/flush", datasource: "logs", want: http.StatusForbidden},
	} {
		req := httptest.NewRequest(tt.method, tt.path, strings.NewReader("x"))
		req.Header.Set(handlers.DatasourceHeader, tt.datasource)
		req = req.WithContext(withAuthUser(req.Context(), agent))

		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, req)

		assert.Equal(t, tt.want, rec.Code, "%s %s", tt.method, tt.path)
	}
}

func TestAccessListsWhatThePersonMayGrant(t *testing.T) {
	t.Parallel()

	idp, idpKey, _ := newTestOIDCProvider(t)
	signer := newDelegationSigner(t)

	everyone := []string{AllowAllAuthenticated}
	core := []string{"core"}
	members := []string{"members"}
	clickhouse := func(name, description string, allowedOrgs []string) ClickHouseClusterConfig {
		return ClickHouseClusterConfig{
			BaseDatasourceConfig: BaseDatasourceConfig{Name: name, Description: description, AllowedOrgs: allowedOrgs},
			Host:                 "example.com", Port: 8123, Username: "u", Password: "p",
		}
	}

	cfg := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeOIDC, Issuers: []OIDCIssuerConfig{
			{IssuerURL: idp.URL, ClientID: "panda-proxy"},
			{IssuerURL: idp.URL, ClientID: "panda-hosted", Delegation: &DelegationConfig{
				Issuer: "https://hosted.example", JWKSURL: signer.server.URL, Audience: "panda-proxy",
			}},
		}},
		ClickHouse: []ClickHouseClusterConfig{clickhouse("xatu", "Xatu data", everyone), clickhouse("raw", "Raw data", core)},
		Prometheus: []PrometheusInstanceConfig{{BaseDatasourceConfig: BaseDatasourceConfig{Name: "metrics", AllowedOrgs: members}, URL: "http://example.com"}},
		Loki:       []LokiInstanceConfig{{BaseDatasourceConfig: BaseDatasourceConfig{Name: "logs", AllowedOrgs: core}, URL: "http://example.com"}},
		EthNode:    &EthNodeInstanceConfig{BaseDatasourceConfig: BaseDatasourceConfig{AllowedOrgs: everyone}, Username: "u", Password: "p"},
		Faucet:     &FaucetInstanceConfig{Username: "u", Password: "p", AllowedOrgs: core},
		Uploads:    &UploadsConfig{Bucket: "b", Endpoint: "http://uploads.example.com", PublicBaseURL: "https://uploads.example.com", AllowedOrgs: members},
		GitHub: &GitHubAPIConfig{
			Token: "t", AllowedOrgs: members,
			Workflows: []GitHubWorkflowConfig{
				{ID: "wf-a", Description: "Workflow A", Repository: "org/repo", Workflow: "a.yaml", Ref: "main"},
				{ID: "wf-b", Description: "Workflow B", Repository: "org/repo", Workflow: "b.yaml", Ref: "main"},
				{ID: "wf-c", Repository: "org/repo", Workflow: "c.yaml", Ref: "main"},
			},
		},
		Authorization: AuthorizationConfig{Policies: `
			@id("member-workflows")
			permit (principal in Group::"members", action in [Action::"dispatch", Action::"read"], resource is Workflow);

			@id("wf-b-read-only")
			forbid (principal, action == Action::"dispatch", resource == Workflow::"wf-b");
		`},
	}
	cfg.ApplyDefaults()

	srv, err := newServer(logrus.New(), cfg, "http://proxy.test", "18082")
	require.NoError(t, err)
	require.NoError(t, srv.authenticator.Start(context.Background()))

	want := AccessResponse{
		Datasources: []AccessDatasource{
			{ID: "clickhouse/xatu", Type: "clickhouse", Name: "xatu", Description: "Xatu data"},
			{ID: "prometheus/metrics", Type: "prometheus", Name: "metrics"},
		},
		Workflows: []AccessWorkflow{
			{ID: "wf-a", Description: "Workflow A"},
			{ID: "wf-c"},
		},
		Features: []string{FeatureEthNode, FeatureUploads},
	}

	tests := []struct {
		name     string
		audience string
		perm     *DelegatedPermissions
	}{
		{name: "direct caller", audience: "panda-proxy"},
		{name: "agent granted nothing", audience: "panda-hosted", perm: &DelegatedPermissions{}},
		{name: "agent granted one datasource and unknown entries", audience: "panda-hosted", perm: &DelegatedPermissions{
			Datasources: []string{"clickhouse/xatu", "clickhouse/missing"},
			Workflows:   []string{"missing"},
			Features:    []string{"github", "teleport"},
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			token := signedRSATokenWithClaims(t, idpKey, idp.URL, jwt.MapClaims{"aud": []string{tt.audience}})
			req := httptest.NewRequest(http.MethodGet, "/access", nil)
			req.Header.Set("Authorization", "Bearer "+token)

			if tt.perm != nil {
				claims := validDelegationClaims(token, "subject-1")
				claims.Permissions = *tt.perm
				req.Header.Set(DelegationHeader, signer.sign(t, claims))
			}

			rec := httptest.NewRecorder()
			srv.mux.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

			var got AccessResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, want, got)
		})
	}
}

func TestAccessWithoutGrantableItems(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		Auth:       AuthConfig{Mode: AuthModeOIDC, Issuers: []OIDCIssuerConfig{{IssuerURL: "https://issuer.example", ClientID: "panda-proxy"}}},
		Prometheus: []PrometheusInstanceConfig{{BaseDatasourceConfig: BaseDatasourceConfig{Name: "metrics", AllowedOrgs: []string{"core"}}, URL: "http://example.com"}},
	}
	cfg.ApplyDefaults()

	srv, err := newServer(logrus.New(), cfg, "http://proxy.test", "18083")
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	srv.handleAccess(rec, requestWithProxyUser(http.MethodGet, "/access", []string{"members"}))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"datasources":[],"workflows":[],"features":[]}`, rec.Body.String())
}
