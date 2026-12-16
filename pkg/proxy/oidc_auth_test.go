package proxy

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/sirupsen/logrus"
)

func TestOIDCAuthenticatorMiddlewareAcceptsValidToken(t *testing.T) {
	t.Parallel()

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":   server.URL,
			"jwks_uri": server.URL + "/keys",
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{
				{
					"kty": "RSA",
					"kid": "test-key",
					"alg": "RS256",
					"use": "sig",
					"n":   base64.RawURLEncoding.EncodeToString(privateKey.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(privateKey.E)).Bytes()),
				},
			},
		})
	})

	authenticator, err := NewOIDCAuthenticator(logrus.New(), OIDCAuthenticatorConfig{
		Issuers: []OIDCIssuerConfig{{IssuerURL: server.URL, ClientID: "panda-proxy"}},
	})
	if err != nil {
		t.Fatalf("NewOIDCAuthenticator failed: %v", err)
	}

	if err := authenticator.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	rawToken := signedRSAToken(t, privateKey, server.URL, "panda-proxy", "user-123")
	handler := authenticator.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := GetAuthUser(r.Context())
		if user == nil {
			t.Fatal("expected auth user in context")
		}
		if user.Subject != "user-123" {
			t.Fatalf("expected subject user-123, got %q", user.Subject)
		}
		if user.Username != "sam" {
			t.Fatalf("expected username sam, got %q", user.Username)
		}
		if len(user.Groups) != 1 || user.Groups[0] != "ethpandaops" {
			t.Fatalf("unexpected groups: %#v", user.Groups)
		}

		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/clickhouse/query", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected status %d, got %d: %s", http.StatusNoContent, rec.Code, rec.Body.String())
	}
}

func TestOIDCAuthenticatorRejectsAudienceMismatch(t *testing.T) {
	t.Parallel()

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":   server.URL,
			"jwks_uri": server.URL + "/keys",
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{
				{
					"kty": "RSA",
					"kid": "test-key",
					"alg": "RS256",
					"use": "sig",
					"n":   base64.RawURLEncoding.EncodeToString(privateKey.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(privateKey.E)).Bytes()),
				},
			},
		})
	})

	authenticator, err := NewOIDCAuthenticator(logrus.New(), OIDCAuthenticatorConfig{
		Issuers: []OIDCIssuerConfig{{IssuerURL: server.URL, ClientID: "panda-proxy"}},
	})
	if err != nil {
		t.Fatalf("NewOIDCAuthenticator failed: %v", err)
	}

	if err := authenticator.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	rawToken := signedRSAToken(t, privateKey, server.URL, "wrong-audience", "user-123")
	handler := authenticator.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/clickhouse/query", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected status %d, got %d", http.StatusUnauthorized, rec.Code)
	}
}

func signedRSAToken(t *testing.T, privateKey *rsa.PrivateKey, issuer, audience, subject string) string {
	t.Helper()

	now := time.Now()
	claims := jwt.MapClaims{
		"iss":                issuer,
		"aud":                []string{audience},
		"sub":                subject,
		"preferred_username": "sam",
		"groups":             []string{"ethpandaops"},
		"iat":                now.Unix(),
		"exp":                now.Add(time.Hour).Unix(),
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = "test-key"

	signed, err := token.SignedString(privateKey)
	if err != nil {
		t.Fatalf("SignedString failed: %v", err)
	}

	return signed
}

func TestOIDCAuthenticatorAcceptsMultipleIssuers(t *testing.T) {
	t.Parallel()

	primaryServer, primaryKey, _ := newTestOIDCProvider(t)
	additionalServer, additionalKey, _ := newTestOIDCProvider(t)

	authenticator, err := NewOIDCAuthenticator(logrus.New(), OIDCAuthenticatorConfig{
		Issuers: []OIDCIssuerConfig{
			{IssuerURL: primaryServer.URL, ClientID: "panda-proxy"},
			{IssuerURL: additionalServer.URL, ClientID: "panda-eval"},
		},
	})
	if err != nil {
		t.Fatalf("NewOIDCAuthenticator failed: %v", err)
	}

	if err := authenticator.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	handler := authenticator.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if GetAuthUser(r.Context()) == nil {
			t.Error("expected auth user in context")
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	tests := []struct {
		name  string
		token string
		want  int
	}{
		{
			name:  "primary issuer token",
			token: signedRSAToken(t, primaryKey, primaryServer.URL, "panda-proxy", "human-1"),
			want:  http.StatusNoContent,
		},
		{
			name:  "additional issuer token",
			token: signedRSAToken(t, additionalKey, additionalServer.URL, "panda-eval", "ci-bot"),
			want:  http.StatusNoContent,
		},
		{
			name:  "additional issuer with wrong audience",
			token: signedRSAToken(t, additionalKey, additionalServer.URL, "panda-proxy", "ci-bot"),
			want:  http.StatusUnauthorized,
		},
		{
			name:  "primary issuer claimed but signed by another key",
			token: signedRSAToken(t, additionalKey, primaryServer.URL, "panda-proxy", "attacker"),
			want:  http.StatusUnauthorized,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/clickhouse/query", nil)
			req.Header.Set("Authorization", "Bearer "+tc.token)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tc.want {
				t.Fatalf("expected status %d, got %d: %s", tc.want, rec.Code, rec.Body.String())
			}
		})
	}
}

// A token from one trusted issuer must never trigger a JWKS fetch from another:
// go-oidc refetches JWKS on every unknown kid, which once made each request
// carrying a fallback-issuer token cost a fetch from the primary IdP.
func TestOIDCAuthenticatorDoesNotFetchOtherIssuersJWKS(t *testing.T) {
	t.Parallel()

	primaryServer, _, primaryJWKSFetches := newTestOIDCProvider(t)
	fallbackServer, fallbackKey, fallbackJWKSFetches := newTestOIDCProvider(t)

	authenticator, err := NewOIDCAuthenticator(logrus.New(), OIDCAuthenticatorConfig{
		Issuers: []OIDCIssuerConfig{
			{IssuerURL: primaryServer.URL, ClientID: "panda-proxy"},
			{IssuerURL: fallbackServer.URL, ClientID: "panda-proxy"},
		},
	})
	if err != nil {
		t.Fatalf("NewOIDCAuthenticator failed: %v", err)
	}
	if err := authenticator.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	handler := authenticator.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	tokens := map[string]int{
		signedRSAToken(t, fallbackKey, fallbackServer.URL, "panda-proxy", "legacy-user"): http.StatusNoContent,
		signedRSAToken(t, fallbackKey, "https://untrusted.example", "panda-proxy", "x"):  http.StatusUnauthorized,
	}
	for range 10 {
		for token, want := range tokens {
			req := httptest.NewRequest(http.MethodGet, "/clickhouse/query", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != want {
				t.Fatalf("expected status %d, got %d: %s", want, rec.Code, rec.Body.String())
			}
		}
	}

	if got := primaryJWKSFetches.Load(); got != 0 {
		t.Fatalf("expected no primary JWKS fetches, got %d", got)
	}
	if got := fallbackJWKSFetches.Load(); got != 1 {
		t.Fatalf("expected one cached fallback JWKS fetch, got %d", got)
	}
}

// Two entries may share an issuer URL with different client IDs (e.g. several
// Dex static clients); tokens for either audience must verify, from one JWKS.
func TestOIDCAuthenticatorAcceptsSameIssuerWithMultipleClientIDs(t *testing.T) {
	t.Parallel()

	server, key, jwksFetches := newTestOIDCProvider(t)

	authenticator, err := NewOIDCAuthenticator(logrus.New(), OIDCAuthenticatorConfig{
		Issuers: []OIDCIssuerConfig{
			{IssuerURL: server.URL, ClientID: "panda-proxy"},
			{IssuerURL: server.URL, ClientID: "panda-eval"},
		},
	})
	if err != nil {
		t.Fatalf("NewOIDCAuthenticator failed: %v", err)
	}
	if err := authenticator.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	handler := authenticator.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	for audience, want := range map[string]int{
		"panda-proxy": http.StatusNoContent,
		"panda-eval":  http.StatusNoContent,
		"other":       http.StatusUnauthorized,
	} {
		req := httptest.NewRequest(http.MethodGet, "/clickhouse/query", nil)
		req.Header.Set("Authorization", "Bearer "+signedRSAToken(t, key, server.URL, audience, "user"))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != want {
			t.Fatalf("audience %q: expected status %d, got %d: %s", audience, want, rec.Code, rec.Body.String())
		}
	}

	if got := jwksFetches.Load(); got != 1 {
		t.Fatalf("expected one shared JWKS fetch, got %d", got)
	}
}

func newTestOIDCProvider(t *testing.T) (*httptest.Server, *rsa.PrivateKey, *atomic.Int64) {
	t.Helper()

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":   server.URL,
			"jwks_uri": server.URL + "/keys",
		})
	})
	var jwksFetches atomic.Int64
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		jwksFetches.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{
				{
					"kty": "RSA",
					"kid": "test-key",
					"alg": "RS256",
					"use": "sig",
					"n":   base64.RawURLEncoding.EncodeToString(privateKey.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(privateKey.E)).Bytes()),
				},
			},
		})
	})

	return server, privateKey, &jwksFetches
}

func TestOIDCAuthenticatorAcceptsTrailingSlashIssuer(t *testing.T) {
	t.Parallel()

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	// Issuer with a path and a trailing slash, like Authentik's
	// ".../application/o/<app>/". go-oidc requires the configured issuer to
	// match the advertised issuer exactly, so the trailing slash must survive.
	issuer := server.URL + "/application/o/panda-proxy/"

	mux.HandleFunc("/application/o/panda-proxy/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":   issuer,
			"jwks_uri": server.URL + "/keys",
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{
				{
					"kty": "RSA",
					"kid": "test-key",
					"alg": "RS256",
					"use": "sig",
					"n":   base64.RawURLEncoding.EncodeToString(privateKey.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(privateKey.E)).Bytes()),
				},
			},
		})
	})

	authenticator, err := NewOIDCAuthenticator(logrus.New(), OIDCAuthenticatorConfig{
		Issuers: []OIDCIssuerConfig{{IssuerURL: issuer, ClientID: "panda-proxy"}},
	})
	if err != nil {
		t.Fatalf("NewOIDCAuthenticator failed: %v", err)
	}
	if err := authenticator.Start(context.Background()); err != nil {
		t.Fatalf("Start failed for trailing-slash issuer: %v", err)
	}

	rawToken := signedRSAToken(t, privateKey, issuer, "panda-proxy", "ci-bot")
	handler := authenticator.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/clickhouse/query", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected %d, got %d: %s", http.StatusNoContent, rec.Code, rec.Body.String())
	}
}

func signedRSATokenWithClaims(t *testing.T, privateKey *rsa.PrivateKey, issuer string, extra jwt.MapClaims) string {
	t.Helper()

	now := time.Now()
	claims := jwt.MapClaims{
		"iss": issuer, "aud": []string{"panda-proxy"}, "sub": "subject-1",
		"preferred_username": "example-user", "groups": []string{"members"},
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}

	for key, value := range extra {
		claims[key] = value
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = "test-key"

	signed, err := token.SignedString(privateKey)
	if err != nil {
		t.Fatalf("SignedString failed: %v", err)
	}

	return signed
}

func TestOIDCAuthenticatorPrincipalClaims(t *testing.T) {
	t.Parallel()

	server, key, _ := newTestOIDCProvider(t)

	asserted := jwt.MapClaims{"principal_type": "user", "principal_id": "github:1001"}
	service := jwt.MapClaims{"principal_type": "service", "principal_id": "bot"}
	invalid := jwt.MapClaims{"principal_type": "robot", "principal_id": "x"}

	for _, tt := range []struct {
		name       string
		mode       string
		claims     jwt.MapClaims
		wantStatus int
		wantType   string
		wantID     string
	}{
		{name: "ignored when not trusted", mode: "", claims: asserted, wantStatus: http.StatusNoContent},
		{name: "optional uses asserted user", mode: PrincipalClaimsOptional, claims: asserted, wantStatus: http.StatusNoContent, wantType: "user", wantID: "github:1001"},
		{name: "optional uses asserted service", mode: PrincipalClaimsOptional, claims: service, wantStatus: http.StatusNoContent, wantType: "service", wantID: "bot"},
		{name: "optional falls back without claims", mode: PrincipalClaimsOptional, wantStatus: http.StatusNoContent},
		{name: "optional rejects invalid claims", mode: PrincipalClaimsOptional, claims: invalid, wantStatus: http.StatusUnauthorized},
		{name: "required rejects missing claims", mode: PrincipalClaimsRequired, wantStatus: http.StatusUnauthorized},
		{name: "required rejects id without type", mode: PrincipalClaimsRequired, claims: jwt.MapClaims{"principal_id": "github:1001"}, wantStatus: http.StatusUnauthorized},
		{name: "required accepts asserted user", mode: PrincipalClaimsRequired, claims: asserted, wantStatus: http.StatusNoContent, wantType: "user", wantID: "github:1001"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			authenticator, err := NewOIDCAuthenticator(logrus.New(), OIDCAuthenticatorConfig{
				Issuers: []OIDCIssuerConfig{{IssuerURL: server.URL, ClientID: "panda-proxy", PrincipalClaims: tt.mode}},
			})
			if err != nil {
				t.Fatalf("NewOIDCAuthenticator failed: %v", err)
			}

			if err := authenticator.Start(context.Background()); err != nil {
				t.Fatalf("Start failed: %v", err)
			}

			var got *AuthUser

			handler := authenticator.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = GetAuthUser(r.Context())
				w.WriteHeader(http.StatusNoContent)
			}))

			req := httptest.NewRequest(http.MethodGet, "/clickhouse/query", nil)
			req.Header.Set("Authorization", "Bearer "+signedRSATokenWithClaims(t, key, server.URL, tt.claims))
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status %d, want %d: %s", rec.Code, tt.wantStatus, rec.Body.String())
			}

			if tt.wantStatus != http.StatusNoContent {
				return
			}

			if got.PrincipalType != tt.wantType || got.PrincipalID != tt.wantID {
				t.Fatalf("principal %q/%q, want %q/%q", got.PrincipalType, got.PrincipalID, tt.wantType, tt.wantID)
			}

			if got.Issuer != server.URL || got.Subject != "subject-1" {
				t.Fatalf("issuer/subject %q/%q", got.Issuer, got.Subject)
			}
		})
	}
}

// TestOIDCAuthenticatorAcceptsAuthentikAccessToken pins that the CLI's bearer,
// the IdP access token, authenticates like the ID token did: Authentik issues
// it as a JWT with the ID token's claims plus azp, scope and uid.
func TestOIDCAuthenticatorAcceptsAuthentikAccessToken(t *testing.T) {
	t.Parallel()

	server, key, _ := newTestOIDCProvider(t)

	authenticator, err := NewOIDCAuthenticator(logrus.New(), OIDCAuthenticatorConfig{
		Issuers: []OIDCIssuerConfig{{IssuerURL: server.URL, ClientID: "panda-proxy"}},
	})
	if err != nil {
		t.Fatalf("NewOIDCAuthenticator failed: %v", err)
	}

	if err := authenticator.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	var got *AuthUser

	handler := authenticator.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = GetAuthUser(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))

	accessToken := signedRSATokenWithClaims(t, key, server.URL, jwt.MapClaims{
		"azp": "panda-proxy", "scope": "openid groups offline_access email", "uid": "7GhWgV6KVshH1XBF",
	})

	req := httptest.NewRequest(http.MethodGet, "/clickhouse/query", nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d, want %d: %s", rec.Code, http.StatusNoContent, rec.Body.String())
	}

	if got == nil || got.Subject != "subject-1" || len(got.Groups) != 1 || got.Groups[0] != "members" {
		t.Fatalf("auth user = %+v", got)
	}
}
