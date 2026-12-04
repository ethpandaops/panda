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
	"strings"
	"testing"
	"time"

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

func (s *delegationSigner) sign(t *testing.T, claims DelegationClaims) string {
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
		Scope:     ScopeRead,
	}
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

	valid := func(token, subject string) func() DelegationClaims {
		return func() DelegationClaims { return validDelegationClaims(token, subject) }
	}
	expired := func() DelegationClaims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.IssuedAt = jwt.NewNumericDate(time.Now().Add(-2 * time.Minute))
		claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
		return claims
	}
	longLived := func() DelegationClaims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(time.Hour))
		return claims
	}
	wrongAudience := func() DelegationClaims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.Audience = jwt.ClaimStrings{"other-proxy"}
		return claims
	}
	issuedInFuture := func() DelegationClaims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.IssuedAt = jwt.NewNumericDate(time.Now().Add(time.Hour))
		claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(time.Hour + time.Minute))
		return claims
	}
	notYetValid := func() DelegationClaims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.NotBefore = jwt.NewNumericDate(time.Now().Add(2 * time.Minute))
		return claims
	}
	expiresBeforeIssued := func() DelegationClaims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.IssuedAt = jwt.NewNumericDate(time.Now().Add(20 * time.Second))
		claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(10 * time.Second))
		return claims
	}
	slightlyAhead := func() DelegationClaims {
		claims := validDelegationClaims(hostedToken, "subject-1")
		claims.IssuedAt = jwt.NewNumericDate(time.Now().Add(5 * time.Second))
		claims.NotBefore = claims.IssuedAt
		return claims
	}

	tests := []struct {
		name       string
		token      string
		claims     func() DelegationClaims
		signer     *delegationSigner
		wantStatus int
		wantScopes []string
	}{
		{name: "valid assertion", token: hostedToken, claims: valid(hostedToken, "subject-1"), wantStatus: http.StatusNoContent, wantScopes: []string{ScopeRead}},
		{name: "missing assertion", token: hostedToken, wantStatus: http.StatusUnauthorized},
		{name: "assertion bound to another token", token: hostedToken, claims: valid(otherHostedToken, "subject-1"), wantStatus: http.StatusUnauthorized},
		{name: "assertion for another subject", token: hostedToken, claims: valid(hostedToken, "subject-2"), wantStatus: http.StatusUnauthorized},
		{name: "expired assertion", token: hostedToken, claims: expired, wantStatus: http.StatusUnauthorized},
		{name: "assertion valid for too long", token: hostedToken, claims: longLived, wantStatus: http.StatusUnauthorized},
		{name: "assertion for another audience", token: hostedToken, claims: wrongAudience, wantStatus: http.StatusUnauthorized},
		{name: "assertion issued in the future", token: hostedToken, claims: issuedInFuture, wantStatus: http.StatusUnauthorized},
		{name: "assertion not yet valid", token: hostedToken, claims: notYetValid, wantStatus: http.StatusUnauthorized},
		{name: "assertion expiring before it is issued", token: hostedToken, claims: expiresBeforeIssued, wantStatus: http.StatusUnauthorized},
		{name: "assertion issued within the clock skew", token: hostedToken, claims: slightlyAhead, wantStatus: http.StatusNoContent, wantScopes: []string{ScopeRead}},
		{name: "assertion from an untrusted signer", token: hostedToken, claims: valid(hostedToken, "subject-1"), signer: otherSigner, wantStatus: http.StatusUnauthorized},
		{name: "first-party token ignores an assertion", token: cliToken, claims: valid(cliToken, "subject-1"), wantStatus: http.StatusNoContent},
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

			if tt.wantScopes == nil {
				assert.Nil(t, got.Delegation)
				return
			}

			require.NotNil(t, got.Delegation)
			assert.Equal(t, tt.wantScopes, got.Delegation.Scopes)
			assert.Equal(t, "grant-1", got.Delegation.Grant)
		})
	}
}

func TestDelegationCapsAuthorization(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		Auth: AuthConfig{Mode: AuthModeOIDC},
		ClickHouse: []ClickHouseClusterConfig{
			{BaseDatasourceConfig: BaseDatasourceConfig{Name: "public", AllowedOrgs: []string{AllowAllAuthenticated}}, Host: "example.com", Port: 8123, Username: "u", Password: "p"},
		},
		EthNode: &EthNodeInstanceConfig{BaseDatasourceConfig: BaseDatasourceConfig{AllowedOrgs: []string{AllowAllAuthenticated}}},
		Faucet:  &FaucetInstanceConfig{Username: "u", Password: "p", AllowedOrgs: []string{"core"}},
		Uploads: &UploadsConfig{AllowedOrgs: []string{"core"}},
		GitHub: &GitHubAPIConfig{
			Token: "t", AllowedOrgs: []string{"core"},
			Workflows: []GitHubWorkflowConfig{{ID: "tests", Repository: "org/repo", Workflow: "tests.yaml", Ref: "main"}},
		},
		Authorization: AuthorizationConfig{Policies: `
			@id("core-workflows")
			permit (principal in Group::"core", action in [Action::"dispatch", Action::"read"], resource == Workflow::"tests");
		`},
	}

	a := newTestAuthorizer(t, logrus.New(), cfg)

	as := func(groups []string, scopes ...string) context.Context {
		user := &AuthUser{Issuer: "https://issuer.example", Subject: "s", Username: "s", Groups: groups, PrincipalType: PrincipalTypeUser, PrincipalID: "github:1"}
		if scopes != nil {
			user.Delegation = &Delegation{Client: "agent", Grant: "g", Scopes: scopes}
		}

		return withAuthUser(context.Background(), user)
	}

	core := []string{"core"}
	none := []string{}

	type check struct {
		ctx                                                          context.Context
		query, nodeRead, nodeWrite, features, dispatch, read, listed bool
	}

	tests := map[string]check{
		"core user without delegation":  {ctx: as(core), query: true, nodeRead: true, nodeWrite: true, features: true, dispatch: true, read: true, listed: true},
		"core agent with read":          {ctx: as(core, ScopeRead), query: true, nodeRead: true, read: true, listed: true},
		"core agent with trigger":       {ctx: as(core, ScopeTrigger), dispatch: true},
		"core agent with both":          {ctx: as(core, ScopeRead, ScopeTrigger), query: true, nodeRead: true, dispatch: true, read: true, listed: true},
		"core agent with no scopes":     {ctx: as(core, none...)},
		"agent cannot exceed its owner": {ctx: as([]string{"members"}, ScopeRead, ScopeTrigger), query: true, nodeRead: true, listed: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, query := a.routeName(tt.ctx, "clickhouse", "public")
			_, nodeRead := a.routeName(withNodeRead(tt.ctx), "ethnode", "")
			_, nodeWrite := a.routeName(tt.ctx, "ethnode", "")

			assert.Equal(t, tt.query, query, "query")
			assert.Equal(t, tt.nodeRead, nodeRead, "node read")
			assert.Equal(t, tt.nodeWrite, nodeWrite, "node write")
			for _, feature := range []string{"github", "uploads", "faucet"} {
				_, ok := a.routeName(tt.ctx, feature, "")
				assert.Equal(t, tt.features, ok, feature)
			}
			assert.Equal(t, tt.dispatch, a.AuthorizeWorkflow(tt.ctx, "dispatch", "tests", false), "dispatch")
			assert.Equal(t, tt.read, a.AuthorizeWorkflow(tt.ctx, "read", "tests", false), "read")
			assert.Equal(t, tt.listed, a.FilterDatasources(tt.ctx, DatasourcesResponse{EthNodeAvailable: true}).EthNodeAvailable, "ethnode listed")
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

	user := func(scopes ...string) *AuthUser {
		user := &AuthUser{Issuer: "https://issuer.example", Subject: "s", Username: "s", PrincipalType: PrincipalTypeUser, PrincipalID: "github:1"}
		if scopes != nil {
			user.Delegation = &Delegation{Client: "agent", Grant: "g", Scopes: scopes}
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
				{user: user(), want: true},
				{user: user(ScopeRead, ScopeTrigger), want: tt.wantRead},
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
		when { context.delegated && !context.scopes.contains("internal") };
	`)
	require.NoError(t, err)

	_, err = ParsePolicies(`@id("panda:mine") permit (principal, action, resource);`)
	require.ErrorContains(t, err, "reserved for built-in policies")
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

	tests := []struct {
		name       string
		claims     jwt.MapClaims
		assertion  bool
		wantStatus int
		wantScopes []string
	}{
		{name: "both audiences without azp", claims: jwt.MapClaims{"aud": bothAudiences}, wantStatus: http.StatusUnauthorized},
		{name: "both audiences without azp and with an assertion", claims: jwt.MapClaims{"aud": bothAudiences}, assertion: true, wantStatus: http.StatusUnauthorized},
		{name: "both audiences, azp names the delegated client", claims: jwt.MapClaims{"aud": bothAudiences, "azp": "panda-hosted"}, assertion: true, wantStatus: http.StatusNoContent, wantScopes: []string{ScopeRead}},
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

				if tt.wantScopes == nil {
					assert.Nil(t, got.Delegation)
					return
				}

				require.NotNil(t, got.Delegation)
				assert.Equal(t, tt.wantScopes, got.Delegation.Scopes)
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

	agent := &AuthUser{Issuer: "https://issuer.example", Subject: "s", Username: "s", Delegation: &Delegation{Client: "agent", Grant: "g", Scopes: []string{ScopeRead}}}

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
