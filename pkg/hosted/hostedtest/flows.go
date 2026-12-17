package hostedtest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// DatabaseEnv names the variable that holds the PostgreSQL URL hosted tests
// use. Tests that need it skip when it is unset.
const DatabaseEnv = "PANDA_HOSTED_TEST_DATABASE_URL"

// CSRFHeader is the header a signed-in browser sends on every request that
// is not a GET.
const CSRFHeader = "X-Panda-CSRF"

const agentClientID = "panda-agent"

// DatabaseURL returns a URL for a fresh schema that is dropped when the test
// ends. When DatabaseEnv is unset it skips the test, or fails it when CI is
// set, so CI cannot pass by skipping every hosted test.
func DatabaseURL(t testing.TB) string {
	t.Helper()

	base := os.Getenv(DatabaseEnv)
	if base == "" && os.Getenv("CI") != "" {
		t.Fatalf("%s is not set, and CI must run the hosted tests", DatabaseEnv)
	}

	if base == "" {
		t.Skipf("%s is not set", DatabaseEnv)
	}

	ctx := context.Background()

	conn, err := pgx.Connect(ctx, base)
	require.NoError(t, err)

	schema := "t_" + strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(randomToken(9)))

	_, err = conn.Exec(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)

	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		_ = conn.Close(context.Background())
	})

	u, err := url.Parse(base)
	require.NoError(t, err)

	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()

	return u.String()
}

// SigningKeyFile writes a new ECDSA P-256 key as PEM and returns its path.
func SigningKeyFile(t testing.TB) string {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	der, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	path := filepath.Join(t.TempDir(), "signing.pem")
	require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600))

	return path
}

// EncryptionKey returns a new base64 encoded 256-bit key.
func EncryptionKey() string {
	key := make([]byte, 32)
	_, _ = rand.Read(key)

	return base64.StdEncoding.EncodeToString(key)
}

// Tokens is a token endpoint response.
type Tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
}

// Login signs sub in through h's browser sign-in, which redirects to idp,
// and returns the session cookie.
func Login(t testing.TB, h http.Handler, idp *IdP, sub string) *http.Cookie {
	t.Helper()

	start := serve(h, httptest.NewRequest(http.MethodGet, "/auth/login", nil))
	require.Equal(t, http.StatusFound, start.Code, start.Body.String())

	loc, err := url.Parse(start.Header().Get("Location"))
	require.NoError(t, err)

	code := idp.NewCode(sub, loc.Query().Get("nonce"))

	cb := httptest.NewRequest(http.MethodGet, "/auth/callback?"+url.Values{"code": {code}, "state": {loc.Query().Get("state")}}.Encode(), nil)
	for _, c := range setCookies(start) {
		cb.AddCookie(c)
	}

	done := serve(h, cb)
	require.Equal(t, http.StatusFound, done.Code, done.Body.String())
	require.Equal(t, "/", done.Header().Get("Location"))

	session := setCookies(done)
	require.Len(t, session, 1, "sign-in should set exactly one session cookie")

	return session[0]
}

// Web sends a signed-in browser request to h, with the CSRF header.
func Web(t testing.TB, h http.Handler, method, target string, session *http.Cookie, body any) *httptest.ResponseRecorder {
	t.Helper()

	var reader io.Reader

	if body != nil {
		data, err := json.Marshal(body)
		require.NoError(t, err)

		reader = strings.NewReader(string(data))
	}

	r := httptest.NewRequest(method, target, reader)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(CSRFHeader, "1")
	r.AddCookie(session)

	return serve(h, r)
}

// DeviceTokens connects an agent through h's device flow, approved by the
// person signed in with session with the given permissions.
func DeviceTokens(t testing.TB, h http.Handler, session *http.Cookie, permissions any) Tokens {
	t.Helper()

	start := form(h, "/device_authorization", url.Values{
		"client_id": {agentClientID}, "scope": {"offline_access"}, "agent_name": {"Shell agent"},
	})
	require.Equal(t, http.StatusOK, start.Code, start.Body.String())

	var device struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
	}
	require.NoError(t, json.Unmarshal(start.Body.Bytes(), &device))

	approve := Web(t, h, http.MethodPost, "/api/hosted/v1/device/"+device.UserCode, session,
		map[string]any{"decision": "allow", "permissions": permissions})
	require.Equal(t, http.StatusOK, approve.Code, approve.Body.String())

	tok := form(h, "/oauth/token", url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {device.DeviceCode}, "client_id": {agentClientID},
	})
	require.Equal(t, http.StatusOK, tok.Code, tok.Body.String())

	var tokens Tokens
	require.NoError(t, json.Unmarshal(tok.Body.Bytes(), &tokens))

	return tokens
}

func form(h http.Handler, target string, values url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(values.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	return serve(h, r)
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)

	return rec
}

func setCookies(rec *httptest.ResponseRecorder) []*http.Cookie {
	var cookies []*http.Cookie

	for _, c := range rec.Result().Cookies() {
		if c.Value != "" {
			cookies = append(cookies, c)
		}
	}

	return cookies
}
