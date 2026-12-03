package proxy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
		ctx                                    context.Context
		query, ethnode, github, dispatch, read bool
	}

	tests := map[string]check{
		"core user without delegation":  {ctx: as(core), query: true, ethnode: true, github: true, dispatch: true, read: true},
		"core agent with read":          {ctx: as(core, ScopeRead), query: true, ethnode: true, read: true},
		"core agent with trigger":       {ctx: as(core, ScopeTrigger), github: true, dispatch: true},
		"core agent with both":          {ctx: as(core, ScopeRead, ScopeTrigger), query: true, ethnode: true, github: true, dispatch: true, read: true},
		"core agent with no scopes":     {ctx: as(core, none...)},
		"agent cannot exceed its owner": {ctx: as([]string{"members"}, ScopeRead, ScopeTrigger), query: true, ethnode: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, query := a.routeName(tt.ctx, "clickhouse", "public")
			_, ethnode := a.routeName(tt.ctx, "ethnode", "")
			_, github := a.routeName(tt.ctx, "github", "")

			assert.Equal(t, tt.query, query, "query")
			assert.Equal(t, tt.ethnode, ethnode, "ethnode")
			assert.Equal(t, tt.github, github, "github")
			assert.Equal(t, tt.dispatch, a.AuthorizeWorkflow(tt.ctx, "dispatch", "tests", false), "dispatch")
			assert.Equal(t, tt.read, a.AuthorizeWorkflow(tt.ctx, "read", "tests", false), "read")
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
