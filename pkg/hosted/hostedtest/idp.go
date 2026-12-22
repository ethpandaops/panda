// Package hostedtest runs the parts of a hosted panda server that tests in
// other packages need: a PostgreSQL schema per test, a fake upstream OIDC
// provider, and the browser and device sign-in flows.
package hostedtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

type user struct {
	groups  []string
	revoked bool
}

// IdP is a fake upstream OIDC provider. Its exported fields change how it
// answers token requests; set them through Configure.
type IdP struct {
	OpaqueAccess      bool
	RefreshOmitsID    bool
	RotateRefresh     bool
	RefreshDelay      time.Duration
	BeforeRefreshFail func()
	RefuseRevocations bool

	t        testing.TB
	server   *httptest.Server
	key      *ecdsa.PrivateKey
	clientID string

	mu           sync.Mutex
	users        map[string]*user
	codes        map[string][2]string
	refresh      map[string]string
	access       map[string]string
	refreshCalls int
	clusterLogin map[string]string
	exchanges    []Exchange
}

// ClusterClient is the client whose sign-ins the provider exchanges for tokens
// that name the person's agent, with the client secret ClusterSecret.
const (
	ClusterClient = "clusters"
	ClusterSecret = "cluster-secret"
)

// Exchange is a token exchange the provider answered with Token.
type Exchange struct {
	Subject  string
	Audience string
	Token    string
}

// NewIdP starts a provider that issues ID tokens for clientID.
func NewIdP(t testing.TB, clientID string) *IdP {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	idp := &IdP{
		t: t, key: key, clientID: clientID, users: map[string]*user{}, codes: map[string][2]string{},
		refresh: map[string]string{}, access: map[string]string{}, clusterLogin: map[string]string{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                idp.server.URL,
			"authorization_endpoint":                idp.server.URL + "/authorize",
			"token_endpoint":                        idp.server.URL + "/token",
			"jwks_uri":                              idp.server.URL + "/jwks",
			"userinfo_endpoint":                     idp.server.URL + "/userinfo",
			"revocation_endpoint":                   idp.server.URL + "/revoke",
			"id_token_signing_alg_values_supported": []string{"ES256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: &key.PublicKey, KeyID: "idp", Algorithm: "ES256", Use: "sig"},
		}})
	})
	mux.HandleFunc("/token", idp.handleToken)
	mux.HandleFunc("/userinfo", idp.handleUserinfo)
	mux.HandleFunc("/revoke", idp.handleRevoke)

	idp.server = httptest.NewServer(mux)
	t.Cleanup(idp.server.Close)

	return idp
}

// URL is the provider's issuer URL.
func (f *IdP) URL() string { return f.server.URL }

// AddUser lets sub sign in, as a member of groups.
func (f *IdP) AddUser(sub string, groups ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.users[sub] = &user{groups: groups}
}

// SetGroups replaces the groups of a user added with AddUser.
func (f *IdP) SetGroups(sub string, groups ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.users[sub].groups = groups
}

// SetRevoked makes the provider refuse or accept sub's tokens.
func (f *IdP) SetRevoked(sub string, revoked bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.users[sub].revoked = revoked
}

// Configure changes the provider's behavior while no request reads it.
func (f *IdP) Configure(fn func(*IdP)) {
	f.mu.Lock()
	defer f.mu.Unlock()

	fn(f)
}

// ForgetRefreshTokens makes every refresh token issued so far invalid.
func (f *IdP) ForgetRefreshTokens() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.refresh = map[string]string{}
}

// Refreshes counts the refresh-token grants the provider has answered.
func (f *IdP) Refreshes() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.refreshCalls
}

// NewCode issues an authorization code that signs sub in with nonce.
func (f *IdP) NewCode(sub, nonce string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	code := randomToken(12)
	f.codes[code] = [2]string{sub, nonce}

	return code
}

// Exchanges lists the token exchanges the provider has answered.
func (f *IdP) Exchanges() []Exchange {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.exchanges)
}

// ClusterSignIns counts the cluster sign-ins that can still be refreshed.
func (f *IdP) ClusterSignIns() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	count := 0

	for refresh := range f.refresh {
		if strings.HasPrefix(refresh, clusterRefresh) {
			count++
		}
	}

	return count
}

// EndClusterAccessTokens makes the cluster access tokens issued so far invalid,
// as a provider does when the person's browser session ends.
func (f *IdP) EndClusterAccessTokens() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.clusterLogin = map[string]string{}
}

// EndClusterSignIns ends every cluster sign-in at the provider.
func (f *IdP) EndClusterSignIns() {
	f.mu.Lock()
	defer f.mu.Unlock()

	for refresh := range f.refresh {
		if strings.HasPrefix(refresh, clusterRefresh) {
			f.endClusterFamily(clusterFamily(refresh))
		}
	}
}

const clusterRefresh = "cluster-"

func clusterFamily(refresh string) string {
	family, _, _ := strings.Cut(refresh, ".")

	return family
}

func (f *IdP) endClusterFamily(family string) {
	for refresh := range f.refresh {
		if clusterFamily(refresh) == family {
			delete(f.refresh, refresh)
		}
	}

	for access, of := range f.clusterLogin {
		if of == family {
			delete(f.clusterLogin, access)
		}
	}
}

func (f *IdP) handleRevoke(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if r.PostFormValue("client_id") != ClusterClient || r.PostFormValue("client_secret") != ClusterSecret {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	if f.RefuseRevocations {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}

	f.endClusterFamily(clusterFamily(r.PostFormValue("token")))
}

func (f *IdP) handleExchange(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")

	subject := r.PostForm.Get("subject_token")
	sub := f.access[subject]
	u, known := f.users[sub]

	if r.PostForm.Get("client_id") != ClusterClient || r.PostForm.Get("client_secret") != ClusterSecret ||
		f.clusterLogin[subject] == "" || !known || u.revoked {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})

		return
	}

	audience := r.PostForm.Get("audience")
	token := f.sign(jwt.MapClaims{
		"iss": f.server.URL, "aud": audience, "preferred_username": "agent:" + sub + "/" + f.clusterLogin[subject],
		"exp": time.Now().Add(time.Hour).Unix(), "jti": randomToken(8),
	})
	f.exchanges = append(f.exchanges, Exchange{Subject: sub, Audience: audience, Token: token})

	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": token, "token_type": "Bearer", "expires_in": 3600})
}

func (f *IdP) handleUserinfo(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	sub, ok := f.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"sub": sub, "preferred_username": sub, "name": strings.ToUpper(sub), "groups": f.users[sub].groups,
		"principal_type": "user", "principal_id": sub,
	})
}

func (f *IdP) sign(claims jwt.MapClaims) string {
	tok := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	tok.Header["kid"] = "idp"

	s, err := tok.SignedString(f.key)
	require.NoError(f.t, err)

	return s
}

func (f *IdP) handleToken(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()

	if r.PostForm.Get("grant_type") == "urn:ietf:params:oauth:grant-type:token-exchange" {
		f.handleExchange(w, r)
		return
	}

	clientID := f.clientID
	if user, _, ok := r.BasicAuth(); ok && user == ClusterClient {
		clientID = ClusterClient
	}

	f.mu.Lock()
	isRefresh := r.PostForm.Get("grant_type") == "refresh_token"
	delay := f.RefreshDelay

	if isRefresh {
		f.refreshCalls++
	}

	_, known := f.refresh[r.PostForm.Get("refresh_token")]
	hook := f.BeforeRefreshFail
	f.mu.Unlock()

	if isRefresh {
		time.Sleep(delay)

		if !known && hook != nil {
			hook()
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	var sub, nonce, refresh string

	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		c, ok := f.codes[r.PostForm.Get("code")]
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})

			return
		}

		delete(f.codes, r.PostForm.Get("code"))
		sub, nonce = c[0], c[1]
		refresh = "rt-" + randomToken(12)

		if clientID == ClusterClient {
			refresh = clusterRefresh + randomToken(6) + ".1"
		}

		f.refresh[refresh] = sub
	case "refresh_token":
		refresh = r.PostForm.Get("refresh_token")
		sub = f.refresh[refresh]

		if clientID == ClusterClient {
			if sub == "" {
				f.endClusterFamily(clusterFamily(refresh))
			}

			delete(f.refresh, refresh)
			refresh = clusterFamily(refresh) + "." + randomToken(6)

			if sub != "" {
				f.refresh[refresh] = sub
			}
		}

		if _, ok := f.refresh[refresh]; ok && f.RotateRefresh && clientID != ClusterClient {
			delete(f.refresh, refresh)
			refresh = "rt-" + randomToken(12)
			f.refresh[refresh] = sub
		}
	}

	u, ok := f.users[sub]
	if !ok || u.revoked {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})

		return
	}

	now := time.Now()
	idClaims := jwt.MapClaims{
		"iss": f.server.URL, "aud": clientID, "sub": sub, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		"preferred_username": sub, "name": strings.ToUpper(sub), "groups": u.groups,
		"principal_type": "user", "principal_id": sub,
	}

	if nonce != "" {
		idClaims["nonce"] = nonce
	}

	access := f.sign(jwt.MapClaims{"iss": f.server.URL, "sub": sub, "jti": randomToken(8), "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	if f.OpaqueAccess {
		access = "opaque-" + randomToken(16)
	}

	f.access[access] = sub
	if clientID == ClusterClient {
		f.clusterLogin[access] = clusterFamily(refresh)
	}

	resp := map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    3600,
		"refresh_token": refresh,
	}

	if !isRefresh || !f.RefreshOmitsID {
		resp["id_token"] = f.sign(idClaims)
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)

	return base64.RawURLEncoding.EncodeToString(b)
}
