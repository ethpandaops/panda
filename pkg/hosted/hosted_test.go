package hosted

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublicAddress(t *testing.T) {
	t.Parallel()

	for addr, want := range map[string]bool{
		"8.8.8.8":           true,
		"2606:4700::1111":   true,
		"10.1.2.3":          false,
		"172.20.0.1":        false,
		"192.168.1.1":       false,
		"127.0.0.1":         false,
		"169.254.169.254":   false,
		"100.96.160.86":     false,
		"0.0.0.0":           false,
		"::1":               false,
		"fd7a:115c:a1e0::1": false,
		"::ffff:10.0.0.1":   false,
		"64:ff9b::a00:1":    false,
		"2002:a00:1::":      false,
		"fe80::1":           false,
	} {
		assert.Equal(t, want, publicAddress(netip.MustParseAddr(addr)), addr)
	}
}

func TestClientMetadataFetchRefusesInternalAddresses(t *testing.T) {
	t.Parallel()

	var hits int

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	r := &clientResolver{http: publicOnlyHTTPClient()}

	_, err := r.fetchMetadata(context.Background(), srv.URL+"/client.json")
	require.ErrorContains(t, err, "non-public address")
	assert.Zero(t, hits)

	_, err = r.fetchMetadata(context.Background(), "http://example.com/client.json")
	require.Error(t, err)
}

func TestIssuerAddedToAuthorizationResponses(t *testing.T) {
	t.Parallel()

	s := &Service{cfg: Config{BaseURL: "https://panda.example"}}

	redirectTo := func(location string) string {
		h := s.addIssuerToRedirects(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, location, http.StatusFound)
		}))

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/authorize/callback", nil))

		return rec.Header().Get("Location")
	}

	withCode, err := url.Parse(redirectTo("https://agent.example/cb?code=abc&state=s"))
	require.NoError(t, err)
	assert.Equal(t, "https://panda.example", withCode.Query().Get("iss"))
	assert.Equal(t, "abc", withCode.Query().Get("code"))

	withError, err := url.Parse(redirectTo("http://127.0.0.1:9/cb?error=access_denied&state=s"))
	require.NoError(t, err)
	assert.Equal(t, "https://panda.example", withError.Query().Get("iss"))

	assert.Equal(t, "https://panda.example/consent/x", redirectTo("https://panda.example/consent/x"))
}

func TestSafeReturnTo(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{
		"/connections":         "/connections",
		"/consent/abc?x=1":     "/consent/abc?x=1",
		"https://evil.example": "/",
		"//evil.example/path":  "/",
		"/\\evil.example":      "/",
		"":                     "/",
		"/\t/evil.example":     "/",
		"/\n/evil.example":     "/",
		"/\r/evil.example":     "/",
		"\t/evil.example":      "/",
		"/connections\t":       "/",
		"/a\\b":                "/",
		"/%09/evil.example":    "/",
		"/%5C/evil.example":    "/",
		"/%2F/evil.example":    "/",
		"/ /evil.example":      "/",
		"/\u00a0/evil.example": "/",
		"/x?next=a b":          "/",
		"https:/evil.example":  "/",
		"/connections#top":     "/connections#top",
	} {
		assert.Equal(t, want, safeReturnTo(in), in)
	}
}

func TestScopesFromPermissions(t *testing.T) {
	t.Parallel()

	scopes, ok := scopesFromPermissions([]string{"trigger", "read", "read"})
	require.True(t, ok)
	assert.Equal(t, []string{"panda:trigger", "panda:read"}, scopes)
	assert.Equal(t, []string{"read", "trigger"}, permissionsFromScopes(scopes))

	_, ok = scopesFromPermissions([]string{"admin"})
	assert.False(t, ok)
}
