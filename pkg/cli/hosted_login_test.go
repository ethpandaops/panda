package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/auth/client"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

type hostedRequest struct {
	method, path, query, authorization string
}

type fakeHostedPanda struct {
	srv *httptest.Server

	mu         sync.Mutex
	requests   []hostedRequest
	deviceForm url.Values
	redirect   string
	verifyBase string
	metadata   map[string]string
	issued     int
	live       map[string]bool
	refreshes  map[string]string
	revoked    []string
}

func newFakeHostedPanda(t *testing.T) *fakeHostedPanda {
	t.Helper()

	f := &fakeHostedPanda{live: map[string]bool{}, refreshes: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)

	return f
}

func (f *fakeHostedPanda) issue() map[string]any {
	f.issued++
	access := fmt.Sprintf("access-%d", f.issued)
	refresh := fmt.Sprintf("refresh-%d", f.issued)
	f.live[access] = true
	f.refreshes[refresh] = access

	return map[string]any{"access_token": access, "refresh_token": refresh, "token_type": "Bearer", "expires_in": 3600}
}

func (f *fakeHostedPanda) serve(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()

	f.mu.Lock()
	defer f.mu.Unlock()

	f.requests = append(f.requests, hostedRequest{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization")})

	base := f.srv.URL

	verifyBase := base
	if f.verifyBase != "" {
		verifyBase = f.verifyBase
	}

	switch {
	case f.redirect != "" && !strings.HasPrefix(r.URL.Path, "/.well-known/"):
		http.Redirect(w, r, f.redirect, http.StatusTemporaryRedirect)
	case r.URL.Path == "/.well-known/openid-configuration":
		metadata := map[string]string{
			"issuer":                        base,
			"token_endpoint":                base + "/oauth/token",
			"device_authorization_endpoint": base + "/device_authorization",
			"revocation_endpoint":           base + "/revoke",
		}
		for key, value := range f.metadata {
			metadata[key] = value
		}

		_ = json.NewEncoder(w).Encode(metadata)
	case r.URL.Path == "/.well-known/oauth-protected-resource":
		_ = json.NewEncoder(w).Encode(map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}})
	case r.URL.Path == "/device_authorization":
		f.deviceForm = r.PostForm
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device_code": "device-1", "user_code": "WDJB-MJHT", "interval": 1, "expires_in": 600,
			"verification_uri": verifyBase + "/device", "verification_uri_complete": verifyBase + "/device?code=WDJB-MJHT",
		})
	case r.URL.Path == "/oauth/token" && r.PostForm.Get("grant_type") == "urn:ietf:params:oauth:grant-type:device_code":
		_ = json.NewEncoder(w).Encode(f.issue())
	case r.URL.Path == "/oauth/token" && r.PostForm.Get("grant_type") == "refresh_token":
		access, ok := f.refreshes[r.PostForm.Get("refresh_token")]
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))

			return
		}

		delete(f.refreshes, r.PostForm.Get("refresh_token"))
		delete(f.live, access)
		_ = json.NewEncoder(w).Encode(f.issue())
	case r.URL.Path == "/revoke":
		token := r.PostForm.Get("token")
		f.revoked = append(f.revoked, token)

		if access, ok := f.refreshes[token]; ok {
			delete(f.refreshes, token)
			delete(f.live, access)
		} else {
			delete(f.live, token)
		}
	case r.URL.Path == "/api/v2/operations/upstream.denied":
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"upstream denied"}`))
	case strings.HasPrefix(r.URL.Path, "/api/v2/"):
		if !f.live[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")] {
			w.Header().Set("WWW-Authenticate", `Bearer realm="panda", resource_metadata="`+base+`/.well-known/oauth-protected-resource"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"not authenticated"}`))

			return
		}

		if serveCatalog(w, r, operatorCatalog()) {
			return
		}

		if r.URL.Path == "/api/v2/search" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"operations": []serverapi.SearchOperation{{ID: "clickhouse.query", Summary: "Run SQL", Tool: "query"}},
				"examples":   serverapi.SearchExamplesResponse{Query: r.URL.Query().Get("q"), Results: []*serverapi.SearchExampleResult{}},
			})

			return
		}

		_, _ = w.Write([]byte(`{"ok":true}`))
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeHostedPanda) take() []hostedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()

	got := f.requests
	f.requests = nil

	return got
}

func writeHostedConfig(t *testing.T, serverURL string) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("server:\n  url: "+serverURL+"\n  auth:\n    mode: hosted\n"), 0o600))

	original := cfgFile
	cfgFile = path

	t.Cleanup(func() { cfgFile = original })
}

func hostedPanda(t *testing.T) (*fakeHostedPanda, serverTarget) {
	t.Helper()

	isolateKubeState(t)

	f := newFakeHostedPanda(t)
	writeHostedConfig(t, f.srv.URL)

	target, err := loadServerTarget()
	require.NoError(t, err)
	require.True(t, target.hosted)

	return f, target
}

func signedIn(t *testing.T, f *fakeHostedPanda, target serverTarget, expiresAt time.Time) {
	t.Helper()

	f.mu.Lock()
	issued := f.issue()
	f.mu.Unlock()

	require.NoError(t, target.hostedLogin().Save(&client.Tokens{
		AccessToken:  issued["access_token"].(string),
		RefreshToken: issued["refresh_token"].(string),
		ExpiresIn:    3600,
		ExpiresAt:    expiresAt,
	}))
}

func TestHostedSignInConnectsAsAnApprovedConnectionAndSignsOutByRevokingIt(t *testing.T) {
	f, target := hostedPanda(t)
	noBrowser(t)

	require.NoError(t, writeCachedCatalog(target.url, `"anonymous"`, []byte(`{}`)))

	stdout, err := runLogin(t, "auth", "login", "--no-browser")
	require.NoError(t, err)
	assert.Contains(t, stdout, "WDJB-MJHT")

	_, err = os.Stat(catalogCachePath(target.url))
	require.ErrorIs(t, err, os.ErrNotExist, "signing in forgets the commands cached for whoever was signed in before")
	require.NoError(t, writeCachedCatalog(target.url, `"connection"`, []byte(`{}`)))
	assert.Contains(t, stdout, f.srv.URL+"/device?code=WDJB-MJHT")

	assert.Equal(t, "panda-agent", f.deviceForm.Get("client_id"))
	assert.Equal(t, "panda offline_access", f.deviceForm.Get("scope"))
	assert.Equal(t, "panda CLI", f.deviceForm.Get("agent_name"))

	for _, req := range f.take() {
		assert.False(t, strings.HasPrefix(req.path, "/api/"), "signing in to hosted panda called %s %s", req.method, req.path)
	}

	info, err := os.Stat(target.hostedLogin().Path())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.True(t, strings.HasPrefix(target.hostedLogin().Path(), filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "panda", "logins")))

	stdout, err = runLogin(t, "auth", "status")
	require.NoError(t, err)
	assert.Contains(t, stdout, "Status: Signed in")

	found, err := searchOperations(context.Background(), "clickhouse")
	require.NoError(t, err)
	assert.Equal(t, "clickhouse.query", found.Operations[0].ID)

	assert.Equal(t, []hostedRequest{{http.MethodGet, "/api/v2/search", "q=clickhouse", "Bearer access-1"}}, f.take())

	_, err = runLogin(t, "auth", "logout")
	require.NoError(t, err)
	assert.Equal(t, []string{"refresh-1"}, f.revoked)
	assert.False(t, f.live["access-1"])

	_, err = os.Stat(target.hostedLogin().Path())
	assert.ErrorIs(t, err, os.ErrNotExist)

	_, err = os.Stat(catalogCachePath(target.url))
	require.ErrorIs(t, err, os.ErrNotExist, "signing out forgets the commands cached for the connection")

	f.take()

	_, err = searchOperations(context.Background(), "clickhouse")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "panda auth login")

	for _, req := range f.take() {
		assert.NotEqual(t, "/api/v2/search", req.path, "panda searched without a sign-in")
	}
}

func TestHostedPandaGetsTheBearerOnlyOnItsAgentAPI(t *testing.T) {
	f, target := hostedPanda(t)
	signedIn(t, f, target, time.Now().Add(time.Hour))

	ctx := context.Background()

	_, err := serverOperationRaw(ctx, "datasources.list", nil)
	require.NoError(t, err)

	_, status, _, err := serverDo(ctx, http.MethodPut, "/upload/link-token", strings.NewReader("data"), nil, nil)
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, status)

	assert.Equal(t, []hostedRequest{
		{http.MethodPost, "/api/v2/operations/datasources.list", "", "Bearer access-1"},
		{http.MethodPut, "/upload/link-token", "", ""},
	}, f.take())

	for _, path := range []string{
		"/api/v1/auth/login", "/api/v1/auth/logout", "/api/v1/auth/status", "/api/v1/infrastructure",
		"/api/v1/operations/clickhouse.query", "/api/v1/search/examples", "/api/v1/uploads/publish",
		"/api/v1/uploads/published", "/api/v1/build/trigger", "/mcp", "/api/v2/operations",
	} {
		_, _, _, err := serverDo(ctx, http.MethodPost, path, nil, nil, nil)

		var refused *hostedRouteError
		require.ErrorAs(t, err, &refused, path)
		assert.Contains(t, err.Error(), "needs a panda server you run yourself")
	}

	assert.Empty(t, f.take(), "panda sent an operator request to hosted panda")

	sink := newFakeHostedPanda(t)
	sinkPort := sink.srv.URL[strings.LastIndex(sink.srv.URL, ":"):]

	for name, location := range map[string]string{
		"an operator route on the same host": f.srv.URL + "/api/v1/auth/login",
		"the same host on another port":      sink.srv.URL + "/api/v1/auth/login",
		"another host":                       "http://localhost" + sinkPort + "/api/v2/operations/datasources.list",
	} {
		f.mu.Lock()
		f.redirect = location
		f.mu.Unlock()

		_, err := serverOperationRaw(ctx, "datasources.list", map[string]any{"datasource": "xatu"})
		require.Error(t, err, name)

		_, status, _, err := serverDo(ctx, http.MethodPut, "/upload/link-token", strings.NewReader("file bytes"), nil, nil)
		require.NoError(t, err, name)
		assert.Equal(t, http.StatusTemporaryRedirect, status, name)

		_, err = loadCatalog(ctx, false, 0)
		require.Error(t, err, name)

		requests := f.take()
		require.Len(t, requests, 3, name)
		assert.Equal(t, "/api/v2/operations/datasources.list", requests[0].path, name)
		assert.Equal(t, "/upload/link-token", requests[1].path, name)
		assert.Equal(t, hostedRequest{http.MethodGet, catalogPath, "", "Bearer access-1"}, requests[2], name)
		assert.Empty(t, sink.take(), "panda followed a redirect to %s", name)
	}
}

func TestHostedAccessOnlySignIn(t *testing.T) {
	for _, action := range []string{"logout", "login"} {
		t.Run(action, func(t *testing.T) {
			f, target := hostedPanda(t)
			f.live["old"] = true
			require.NoError(t, target.hostedLogin().Save(&client.Tokens{AccessToken: "old", ExpiresAt: time.Now().Add(time.Hour)}))

			args := []string{"auth", action}
			if action == "login" {
				args = append(args, "--no-browser")
			}

			out, err := runLogin(t, args...)
			require.NoError(t, err)
			assert.False(t, f.live["old"])
			assert.Contains(t, out, f.srv.URL+"/connections")
			stored, err := target.hostedLogin().Load()
			require.NoError(t, err)
			if action == "logout" {
				assert.Nil(t, stored)
			} else {
				require.NotNil(t, stored)
				assert.True(t, f.live[stored.AccessToken])
			}
		})
	}
}

func TestHostedPandaRefreshesTheConnectionsToken(t *testing.T) {
	f, target := hostedPanda(t)
	signedIn(t, f, target, time.Now().Add(-time.Minute))

	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			_, err := searchOperations(t.Context(), "")
			assert.NoError(t, err)
		})
	}
	wg.Wait()

	requests := f.take()
	require.Len(t, requests, 7)
	assert.Equal(t, "/oauth/token", requests[1].path)
	for _, req := range requests[2:] {
		assert.Equal(t, hostedRequest{http.MethodGet, "/api/v2/search", "q=", "Bearer access-2"}, req)
	}

	stored, err := target.hostedLogin().Load()
	require.NoError(t, err)
	assert.Equal(t, "refresh-2", stored.RefreshToken)
}

func TestHostedPandaRejectingTheTokenAsksForASignIn(t *testing.T) {
	f, target := hostedPanda(t)
	signedIn(t, f, target, time.Now().Add(time.Hour))

	_, err := serverOperationRaw(t.Context(), "upstream.denied", nil)
	var upstream *apiError
	require.ErrorAs(t, err, &upstream)
	assert.Equal(t, http.StatusUnauthorized, upstream.Status)
	assert.Equal(t, "upstream denied", upstream.Message)
	var signIn *hostedSignInError
	assert.NotErrorAs(t, err, &signIn)

	f.mu.Lock()
	f.live = map[string]bool{}
	f.mu.Unlock()

	_, err = serverOperationRaw(context.Background(), "datasources.list", nil)

	require.ErrorAs(t, err, &signIn)
	assert.Contains(t, err.Error(), "run 'panda auth login'")
}

func TestHostedSearchSendsItsFiltersToTheAgentSearch(t *testing.T) {
	f, target := hostedPanda(t)
	signedIn(t, f, target, time.Now().Add(time.Hour))

	ctx := context.Background()

	examples, err := searchExamples(ctx, "blocks", "blocks", "xatu", 4)
	require.NoError(t, err)
	assert.Equal(t, "blocks", examples.Query)

	assert.Equal(t, []hostedRequest{{
		http.MethodGet, "/api/v2/search", "category=blocks&dataset=xatu&limit=4&q=blocks&type=examples", "Bearer access-1",
	}}, f.take())

	_, err = searchRunbooks(ctx, "finality", "", 0)
	require.Error(t, err, "a search without runbooks in its answer is an error")
	assert.Equal(t, []hostedRequest{{http.MethodGet, "/api/v2/search", "q=finality&type=runbooks", "Bearer access-1"}}, f.take())

	_, err = searchEIPs(ctx, "blobs", "", "Core", "", 0)
	require.Error(t, err)
	assert.Empty(t, f.take())
}

func TestHostedModeIsChosenExplicitlyAndNeedsHTTPS(t *testing.T) {
	isolateKubeState(t)

	for serverURL, wantErr := range map[string]string{
		"https://panda.example":  "",
		"http://127.0.0.1:2480":  "",
		"http://localhost:2480":  "",
		"http://panda.example":   "must be an https URL",
		"http://192.168.1.2:443": "must be an https URL",
	} {
		writeHostedConfig(t, serverURL)

		target, err := loadServerTarget()
		if wantErr == "" {
			require.NoError(t, err, serverURL)
			assert.True(t, target.hosted, serverURL)

			continue
		}

		require.Error(t, err, serverURL)
		assert.Contains(t, err.Error(), wantErr, serverURL)
	}

	writeHostedConfig(t, "https://panda.example")

	target, err := loadServerTarget()
	require.NoError(t, err)
	assert.True(t, target.sameOrigin("https://panda.example/device?code=WDJB-MJHT"))
	assert.False(t, target.sameOrigin("https://phish.example/device?code=WDJB-MJHT"), "panda would open another site's sign-in page")
	assert.False(t, target.sameOrigin("http://panda.example/device?code=WDJB-MJHT"))

	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("server:\n  url: https://panda.example\n  auth:\n    mode: oidc\n"), 0o600))
	cfgFile = path

	_, err = loadServerTarget()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `server.auth.mode "oidc"`)

	setClientConfig(t, "http://panda.example")

	target, err = loadServerTarget()
	require.NoError(t, err)
	assert.False(t, target.hosted)

	req := httptest.NewRequest(http.MethodGet, "http://panda.example/api/v1/auth/status", nil)
	require.NoError(t, target.authorize(req, "/api/v1/auth/status"))
	assert.Empty(t, req.Header.Get("Authorization"), "panda sent a bearer to a server it runs itself")
}

func TestHostedUploadsPublishOnlyFromThePreviewPage(t *testing.T) {
	f, target := hostedPanda(t)
	signedIn(t, f, target, time.Now().Add(time.Hour))

	_, _, err := runPandaCommand(t, "upload", "--public", "-", "--name", "a.txt")
	t.Cleanup(func() { uploadPublic, uploadName = false, "" })

	require.Error(t, err)
	assert.Contains(t, err.Error(), "only from its preview page")
	assert.Equal(t, []hostedRequest{{http.MethodGet, catalogPath, "", "Bearer access-1"}}, f.take(), "panda only read the server's commands")
}

func TestHostedSignInRefusesSignInPagesAndEndpointsOffTheServer(t *testing.T) {
	f, target := hostedPanda(t)

	other := newFakeHostedPanda(t)

	opened := ""
	browser := openBrowser
	openBrowser = func(url string) error { opened = url; return nil }
	t.Cleanup(func() { openBrowser = browser })

	f.verifyBase = "https://phish.example"

	stdout, err := runLogin(t, "auth", "login")
	require.ErrorContains(t, err, "sign-in page on another site")
	assert.NotContains(t, stdout, "phish.example", "panda showed a sign-in page on another site")
	assert.Empty(t, opened, "panda opened a sign-in page on another site")

	f.verifyBase = ""

	for _, endpoint := range []string{"token_endpoint", "device_authorization_endpoint"} {
		f.metadata = map[string]string{endpoint: other.srv.URL + "/oauth/token"}

		_, err = runLogin(t, "auth", "login", "--no-browser")
		require.ErrorContains(t, err, endpoint, endpoint)
		assert.Empty(t, other.take(), "panda used a %s on another site", endpoint)
	}

	f.metadata = map[string]string{"token_endpoint": strings.Replace(f.srv.URL, "http://", "https://", 1) + "/oauth/token"}

	_, err = runLogin(t, "auth", "login", "--no-browser")
	require.ErrorContains(t, err, "token_endpoint", "a token endpoint on another scheme")

	f.metadata = nil
	signedIn(t, f, target, time.Now().Add(time.Hour))
	f.metadata = map[string]string{"revocation_endpoint": other.srv.URL + "/revoke"}

	_, err = runLogin(t, "auth", "logout")
	require.Error(t, err)
	assert.Empty(t, f.revoked)
	assert.Empty(t, other.take(), "the refresh token went to a revocation endpoint on another site")
}

func TestPandaWithoutHostedModeSaysHowToSignInToHostedPanda(t *testing.T) {
	isolateKubeState(t)

	f := newFakeHostedPanda(t)
	setClientConfig(t, f.srv.URL)

	_, err := serverOperationRaw(context.Background(), "datasources.list", nil)

	var needed *hostedModeNeededError
	require.ErrorAs(t, err, &needed)
	assert.Contains(t, err.Error(), "set auth.mode: hosted under server")
	assert.Contains(t, err.Error(), "panda auth login")

	_, err = runLogin(t, "auth", "login", "--no-browser")
	require.ErrorAs(t, err, &needed, "auth login against hosted panda without hosted mode")

	for _, req := range f.take() {
		assert.Empty(t, req.authorization, "panda sent a bearer to %s without hosted mode", req.path)
	}
}

func TestHostedModeIsRefusedFromTheWorkingDirectory(t *testing.T) {
	isolateKubeState(t)

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("server:\n  url: https://panda.example\n  auth:\n    mode: hosted\n"), 0o600))
	t.Chdir(dir)

	original := cfgFile
	cfgFile = ""

	t.Cleanup(func() { cfgFile = original })

	_, err := loadServerTarget()
	require.ErrorContains(t, err, "refuses the server.auth section")

	named := filepath.Join(dir, "named.yaml")
	require.NoError(t, os.WriteFile(named, []byte("server:\n  url: https://panda.example\n  auth:\n    mode: hosted\n"), 0o600))
	cfgFile = named

	target, err := loadServerTarget()
	require.NoError(t, err)
	assert.True(t, target.hosted)
}
