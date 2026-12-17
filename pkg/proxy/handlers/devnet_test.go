package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testTokenURL   = "https://idp.example/application/o/token/"
	coreCaller     = "core-caller-token"
	memberCaller   = "member-caller-token"
	outsiderCaller = "outsider-caller-token"
)

// devnetUpstream stands in for the IdP token endpoint, every devnet
// authenticatoor and every service: the handler's transport is pointed at
// it, so URLs, Host headers and headers are exactly what would go on the wire.
type devnetUpstream struct {
	mu sync.Mutex

	exchanges     []url.Values
	exchangeError int // non-zero: the IdP answers this status

	mints      []*http.Request
	mintStatus map[string]int    // auth host -> status override
	mintBody   map[string]string // auth host -> 200 body override

	seen     []*http.Request
	upstream int
	planted  http.Header // response headers the service sends back
}

func (u *devnetUpstream) RoundTrip(req *http.Request) (*http.Response, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	respond := func(status int, body string) *http.Response {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}
	}

	switch {
	case req.URL.String() == testTokenURL:
		body, _ := io.ReadAll(req.Body)
		form, _ := url.ParseQuery(string(body))
		u.exchanges = append(u.exchanges, form)

		if u.exchangeError != 0 {
			return respond(u.exchangeError, `upstream failure`), nil
		}

		if assertion := form.Get("client_assertion"); assertion != coreCaller && assertion != memberCaller {
			return respond(http.StatusBadRequest, `{"error":"invalid_grant"}`), nil
		}

		return respond(http.StatusOK, fmt.Sprintf(`{"access_token":"devnet-at-%d","expires_in":300}`, len(u.exchanges))), nil

	case strings.HasPrefix(req.URL.Host, "auth."):
		u.mints = append(u.mints, req.Clone(req.Context()))

		if status := u.mintStatus[req.URL.Host]; status != 0 {
			return respond(status, ``), nil
		}

		if body, ok := u.mintBody[req.URL.Host]; ok {
			return respond(http.StatusOK, body), nil
		}

		if !strings.HasPrefix(req.Header.Get("Authorization"), "Bearer devnet-at-") {
			return respond(http.StatusUnauthorized, ``), nil
		}

		return respond(http.StatusOK, fmt.Sprintf(`{"token":"jwt-%d","user":"alice@example.com","expr":%d,"now":0}`,
			len(u.mints), time.Now().Add(30*time.Minute).Unix())), nil
	}

	u.seen = append(u.seen, req.Clone(req.Context()))

	status := http.StatusOK
	if u.upstream != 0 {
		status = u.upstream
	}

	resp := respond(status, `{"ok":true}`)
	for k, v := range u.planted {
		resp.Header[k] = v
	}

	return resp, nil
}

func (u *devnetUpstream) counts() (exchanges, mints, seen int) {
	u.mu.Lock()
	defer u.mu.Unlock()

	return len(u.exchanges), len(u.mints), len(u.seen)
}

func testIdentity() *DevnetIdentityConfig {
	return &DevnetIdentityConfig{TokenURL: testTokenURL, ClientID: "devnet-relay"}
}

func newTestDevnetHandler(cfg DevnetConfig, upstream http.RoundTripper) *DevnetHandler {
	if cfg.Services == nil {
		cfg.Services = []string{"spamoor", "assertoor"}
	}

	return newDevnetHandler(logrus.New(), cfg, upstream)
}

func serveDevnetAs(h http.Handler, caller, method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if caller != "" {
		// The proxy hands the verified caller token over in the context and
		// strips the header; a header that slipped through must still not
		// reach the service.
		req = req.WithContext(WithCallerToken(req.Context(), caller))
		req.Header.Set("Authorization", "Bearer "+caller)
	}

	req.Header.Set("Cookie", "session=browser")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

func serveDevnet(h http.Handler, method, target string) *httptest.ResponseRecorder {
	return serveDevnetAs(h, coreCaller, method, target)
}

func TestDevnetHandlerRejectsPaths(t *testing.T) {
	upstream := &devnetUpstream{}
	h := newTestDevnetHandler(DevnetConfig{Services: []string{"spamoor"}, Identity: testIdentity()}, upstream)

	tests := []struct {
		name   string
		path   string
		status int
	}{
		{"too short", "/devnet/spamoor/glamsterdam-devnet-8", http.StatusBadRequest},
		{"unconfigured service", "/devnet/assertoor/glamsterdam-devnet-8/api/v1/tests", http.StatusNotFound},
		{"unknown service", "/devnet/dora/glamsterdam-devnet-8/api/v1/epochs", http.StatusNotFound},
		{"dotted label", "/devnet/spamoor/evil.example.com/api/spammers", http.StatusBadRequest},
		{"uppercase label", "/devnet/spamoor/Devnet/api/spammers", http.StatusBadRequest},
		{"web ui path", "/devnet/spamoor/glamsterdam-devnet-8/wallets", http.StatusBadRequest},
		{"metrics path", "/devnet/spamoor/glamsterdam-devnet-8/metrics", http.StatusBadRequest},
		{"dot segments", "/devnet/spamoor/glamsterdam-devnet-8/api/../metrics", http.StatusBadRequest},
		{"double slash", "/devnet/spamoor/glamsterdam-devnet-8/api//spammers", http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serveDevnet(h, http.MethodGet, tt.path)
			assert.Equal(t, tt.status, rec.Code, rec.Body.String())
		})
	}

	exchanges, mints, seen := upstream.counts()
	assert.Zero(t, exchanges+mints, "rejected paths must not acquire tokens")
	assert.Zero(t, seen, "rejected paths must not reach a service")
}

func TestDevnetHandlerActsAsTheCaller(t *testing.T) {
	upstream := &devnetUpstream{}
	h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

	for range 2 {
		rec := serveDevnet(h, http.MethodPost, "/devnet/spamoor/heze-devnet-2/api/spammer/7/pause?x=1")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, "alice@example.com", rec.Header().Get(DevnetIdentityHeader))
		assert.Empty(t, rec.Header().Get(DevnetIdentityReasonHeader))
	}

	require.Len(t, upstream.exchanges, 1, "the exchanged token is cached per caller")
	ex := upstream.exchanges[0]
	assert.Equal(t, "client_credentials", ex.Get("grant_type"))
	assert.Equal(t, "devnet-relay", ex.Get("client_id"))
	assert.Equal(t, "urn:ietf:params:oauth:client-assertion-type:jwt-bearer", ex.Get("client_assertion_type"))
	assert.Equal(t, coreCaller, ex.Get("client_assertion"))
	assert.Equal(t, "openid email profile groups", ex.Get("scope"))

	require.Len(t, upstream.mints, 1, "the devnet token is cached per caller and devnet")
	mint := upstream.mints[0]
	assert.Equal(t, "https://auth.heze-devnet-2.ethpandaops.io/authentik/token", mint.URL.String())
	assert.Equal(t, "Bearer devnet-at-1", mint.Header.Get("Authorization"), "devnets only see the exchanged token")

	require.Len(t, upstream.seen, 2)
	out := upstream.seen[0]
	assert.Equal(t, "https", out.URL.Scheme)
	assert.Equal(t, "spamoor.heze-devnet-2.ethpandaops.io", out.URL.Host)
	assert.Equal(t, "spamoor.heze-devnet-2.ethpandaops.io", out.Host, "services bind tokens to Host")
	assert.Equal(t, "/api/spammer/7/pause", out.URL.Path)
	assert.Equal(t, "x=1", out.URL.RawQuery)
	assert.Equal(t, http.MethodPost, out.Method)
	assert.Equal(t, "Bearer jwt-1", out.Header.Get("Authorization"), "caller bearer is replaced")
	assert.Empty(t, out.Header.Get("Cookie"))

	// A second devnet reuses the exchanged token but mints its own JWT.
	rec := serveDevnet(h, http.MethodGet, "/devnet/assertoor/glamsterdam-devnet-8/api/v1/tests")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Len(t, upstream.exchanges, 1)
	assert.Len(t, upstream.mints, 2)
	assert.Equal(t, "assertoor.glamsterdam-devnet-8.ethpandaops.io", upstream.seen[2].Host)
}

func TestDevnetHandlerRelaysUpgradoor(t *testing.T) {
	upstream := &devnetUpstream{}
	h := newTestDevnetHandler(DevnetConfig{Services: []string{"upgradoor"}, Identity: testIdentity()}, upstream)

	rec := serveDevnet(h, http.MethodPost, "/devnet/upgradoor/pq-devnet-2/api/v1/actions/resume")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	out := upstream.seen[0]
	assert.Equal(t, "upgradoor.pq-devnet-2.ethpandaops.io", out.URL.Host)
	assert.Equal(t, "upgradoor.pq-devnet-2.ethpandaops.io", out.Host)
	assert.Equal(t, "/api/v1/actions/resume", out.URL.Path)
	assert.Equal(t, "Bearer jwt-1", out.Header.Get("Authorization"))
}

func TestDevnetHandlerNeverSharesTokensAcrossCallers(t *testing.T) {
	upstream := &devnetUpstream{}
	h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

	require.Equal(t, http.StatusOK, serveDevnet(h, http.MethodPost, "/devnet/spamoor/dev-1/api/spammer/1/start").Code)

	rec := serveDevnetAs(h, outsiderCaller, http.MethodPost, "/devnet/spamoor/dev-1/api/spammer/1/start")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "anonymous", rec.Header().Get(DevnetIdentityHeader))
	assert.Empty(t, upstream.seen[1].Header.Get("Authorization"), "an outsider never rides on a member's cached token")
}

func TestDevnetHandlerRefusedExchangeRelaysAnonymously(t *testing.T) {
	upstream := &devnetUpstream{}
	h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

	for range 2 {
		rec := serveDevnetAs(h, outsiderCaller, http.MethodGet, "/devnet/spamoor/dev-1/api/spammers")
		require.Equal(t, http.StatusOK, rec.Code, "public reads still work")
		assert.Equal(t, "anonymous", rec.Header().Get(DevnetIdentityHeader))
		assert.Contains(t, rec.Header().Get(DevnetIdentityReasonHeader), "refused the devnet token exchange (invalid_grant)")
	}

	exchanges, mints, seen := upstream.counts()
	assert.Equal(t, 1, exchanges, "a refusal is cached")
	assert.Zero(t, mints)
	require.Equal(t, 2, seen)
	assert.Empty(t, upstream.seen[0].Header.Get("Authorization"))
}

func TestDevnetHandlerDevnetWithoutBearerProviderRelaysAnonymously(t *testing.T) {
	upstream := &devnetUpstream{mintStatus: map[string]int{"auth.old-devnet.ethpandaops.io": http.StatusNotFound}}
	h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

	rec := serveDevnet(h, http.MethodGet, "/devnet/spamoor/old-devnet/api/spammers")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "anonymous", rec.Header().Get(DevnetIdentityHeader))
	assert.Contains(t, rec.Header().Get(DevnetIdentityReasonHeader), "predates bearer support")
	assert.Empty(t, upstream.seen[0].Header.Get("Authorization"))
}

func TestDevnetHandlerCallerWithoutGrantRelaysAnonymously(t *testing.T) {
	upstream := &devnetUpstream{mintStatus: map[string]int{"auth.dev-1.ethpandaops.io": http.StatusForbidden}}
	h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

	rec := serveDevnet(h, http.MethodGet, "/devnet/spamoor/dev-1/api/spammers")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "anonymous", rec.Header().Get(DevnetIdentityHeader))
	assert.Contains(t, rec.Header().Get(DevnetIdentityReasonHeader), "no access group in the devnet's grants")
	assert.Empty(t, upstream.seen[0].Header.Get("Authorization"))
}

func TestDevnetHandlerUpstream401KeepsCachedRefusal(t *testing.T) {
	upstream := &devnetUpstream{
		mintStatus: map[string]int{"auth.old-devnet.ethpandaops.io": http.StatusNotFound},
		upstream:   http.StatusUnauthorized,
	}
	h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

	for range 3 {
		rec := serveDevnet(h, http.MethodPost, "/devnet/spamoor/old-devnet/api/spammer/1/start")
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.Equal(t, "anonymous", rec.Header().Get(DevnetIdentityHeader))
	}

	_, mints, _ := upstream.counts()
	assert.Equal(t, 1, mints, "a 401 on an anonymous write must not evict the cached refusal")
}

func TestDevnetHandlerInfrastructureFailuresFail(t *testing.T) {
	t.Run("idp error", func(t *testing.T) {
		upstream := &devnetUpstream{exchangeError: http.StatusBadGateway}
		h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

		rec := serveDevnet(h, http.MethodGet, "/devnet/spamoor/dev-1/api/spammers")
		assert.Equal(t, http.StatusBadGateway, rec.Code)
		assert.Contains(t, rec.Body.String(), "token exchange")
		assert.Empty(t, upstream.seen, "no silent downgrade to anonymous")
	})

	t.Run("idp rate limited is not a refusal", func(t *testing.T) {
		upstream := &devnetUpstream{exchangeError: http.StatusTooManyRequests}
		h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

		rec := serveDevnet(h, http.MethodGet, "/devnet/spamoor/dev-1/api/spammers")
		assert.Equal(t, http.StatusBadGateway, rec.Code)
		assert.Contains(t, rec.Body.String(), "rate limited")
		assert.Empty(t, upstream.seen)
	})

	t.Run("authenticatoor rate limited is not a refusal", func(t *testing.T) {
		upstream := &devnetUpstream{mintStatus: map[string]int{"auth.dev-1.ethpandaops.io": http.StatusTooManyRequests}}
		h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

		rec := serveDevnet(h, http.MethodGet, "/devnet/spamoor/dev-1/api/spammers")
		assert.Equal(t, http.StatusBadGateway, rec.Code)
		assert.Contains(t, rec.Body.String(), "rate limited")
		assert.Empty(t, upstream.seen)
	})

	t.Run("authenticatoor error", func(t *testing.T) {
		upstream := &devnetUpstream{mintStatus: map[string]int{"auth.dev-1.ethpandaops.io": http.StatusInternalServerError}}
		h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

		rec := serveDevnet(h, http.MethodGet, "/devnet/spamoor/dev-1/api/spammers")
		assert.Equal(t, http.StatusBadGateway, rec.Code)
		assert.Empty(t, upstream.seen)
	})
}

func TestDevnetHandlerAnonymousWithoutIdentity(t *testing.T) {
	tests := []struct {
		name   string
		cfg    DevnetConfig
		caller string
		reason string
	}{
		{"no identity configured", DevnetConfig{}, coreCaller, "no devnet identity exchange configured"},
		{"no caller token", DevnetConfig{Identity: testIdentity()}, "", "carried no caller token"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream := &devnetUpstream{}
			h := newTestDevnetHandler(tt.cfg, upstream)

			rec := serveDevnetAs(h, tt.caller, http.MethodGet, "/devnet/spamoor/dev-1/api/spammers")
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, "anonymous", rec.Header().Get(DevnetIdentityHeader))
			assert.Contains(t, rec.Header().Get(DevnetIdentityReasonHeader), tt.reason)
			assert.Empty(t, upstream.exchanges)
			assert.Empty(t, upstream.seen[0].Header.Get("Authorization"))
		})
	}
}

func TestDevnetHandlerUpstreamCannotPlantIdentityHeaders(t *testing.T) {
	upstream := &devnetUpstream{planted: http.Header{
		DevnetIdentityHeader:       {"root@example.com"},
		DevnetIdentityReasonHeader: {"planted"},
	}}
	h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

	rec := serveDevnet(h, http.MethodGet, "/devnet/spamoor/dev-1/api/spammers")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "alice@example.com", rec.Header().Get(DevnetIdentityHeader))
	assert.Empty(t, rec.Header().Get(DevnetIdentityReasonHeader))
}

func TestDevnetHandlerConfiguredProviderAndSuffix(t *testing.T) {
	upstream := &devnetUpstream{}
	id := testIdentity()
	id.AuthenticatoorProvider = "ethpandaops"
	id.Scopes = []string{"openid", "groups"}
	h := newTestDevnetHandler(DevnetConfig{DomainSuffix: "example.org", Identity: id}, upstream)

	rec := serveDevnet(h, http.MethodGet, "/devnet/spamoor/dev-1/api/spammers")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "openid groups", upstream.exchanges[0].Get("scope"))
	assert.Equal(t, "https://auth.dev-1.example.org/ethpandaops/token", upstream.mints[0].URL.String())
	assert.Equal(t, "spamoor.dev-1.example.org", upstream.seen[0].Host)
}

func TestDevnetHandlerUpstream401ForgetsToken(t *testing.T) {
	upstream := &devnetUpstream{upstream: http.StatusUnauthorized}
	h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

	rec := serveDevnet(h, http.MethodPost, "/devnet/spamoor/dev-1/api/spammer/1/start")
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "upstream status passes through")

	upstream.upstream = 0
	rec = serveDevnet(h, http.MethodPost, "/devnet/spamoor/dev-1/api/spammer/1/start")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Len(t, upstream.mints, 2, "a rejected token is re-minted")
	assert.Len(t, upstream.exchanges, 1, "the exchanged token is still valid")
	assert.Equal(t, "Bearer jwt-2", upstream.seen[1].Header.Get("Authorization"))
}

func TestParseDevnetPath(t *testing.T) {
	service, label, rest, ok := ParseDevnetPath("/devnet/spamoor/dev-1/api/spammers")
	require.True(t, ok)
	assert.Equal(t, "spamoor", service)
	assert.Equal(t, "dev-1", label)
	assert.Equal(t, "/api/spammers", rest)

	_, _, _, ok = ParseDevnetPath("/devnet/spamoor")
	assert.False(t, ok)
}

// stallingMint blocks mints for one auth host until released; everything
// else answers immediately.
type stallingMint struct {
	devnetUpstream
	stallHost string
	release   chan struct{}
	stalled   chan struct{}
	stallOnce sync.Once
	stalls    int
	stallMu   sync.Mutex
}

func (s *stallingMint) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == s.stallHost {
		s.stallMu.Lock()
		s.stalls++
		s.stallMu.Unlock()
		s.stallOnce.Do(func() { close(s.stalled) })
		<-s.release
	}

	return s.devnetUpstream.RoundTrip(req)
}

func TestDevnetHandlerSlowMintDoesNotStallOtherDevnets(t *testing.T) {
	upstream := &stallingMint{
		stallHost: "auth.slow-devnet.ethpandaops.io",
		release:   make(chan struct{}),
		stalled:   make(chan struct{}),
	}
	h := newTestDevnetHandler(DevnetConfig{Services: []string{"spamoor"}, Identity: testIdentity()}, upstream)

	require.Equal(t, http.StatusOK, serveDevnet(h, http.MethodGet, "/devnet/spamoor/fast-devnet/api/spammers").Code)

	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.Equal(t, http.StatusOK, serveDevnet(h, http.MethodGet, "/devnet/spamoor/slow-devnet/api/spammers").Code)
		}()
	}

	<-upstream.stalled

	done := make(chan int, 1)
	go func() { done <- serveDevnet(h, http.MethodGet, "/devnet/spamoor/fast-devnet/api/spammers").Code }()

	select {
	case code := <-done:
		assert.Equal(t, http.StatusOK, code)
	case <-time.After(2 * time.Second):
		t.Fatal("a stalled mint for one devnet blocked a cached devnet")
	}

	close(upstream.release)
	wg.Wait()

	assert.Equal(t, 1, upstream.stalls, "concurrent requests for one devnet share a single mint")
}

func decodeDevnetToken(t *testing.T, rec *httptest.ResponseRecorder) DevnetToken {
	t.Helper()

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var token DevnetToken
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &token))

	return token
}

func TestDevnetTokenMintsAFreshTokenPerCall(t *testing.T) {
	upstream := &devnetUpstream{}
	h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

	rec := serveDevnet(h, http.MethodPost, "/devnet/token/heze-devnet-2?host=evil.example.com")
	first := decodeDevnetToken(t, rec)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	assert.Equal(t, "no-cache", rec.Header().Get("Pragma"))

	var fields map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &fields))
	assert.ElementsMatch(t, []string{"token", "user", "expires_at"}, slices.Collect(maps.Keys(fields)))

	assert.Equal(t, "jwt-1", first.Token)
	assert.Equal(t, "alice@example.com", first.User)
	assert.WithinDuration(t, time.Now().Add(30*time.Minute), first.ExpiresAt, 5*time.Second,
		"expires_at is the authenticatoor's expiry, not the relay's cache deadline")

	second := decodeDevnetToken(t, serveDevnet(h, http.MethodPost, "/devnet/token/heze-devnet-2"))
	assert.Equal(t, "jwt-2", second.Token, "each call mints a token with its full lifetime")

	exchanges, mints, seen := upstream.counts()
	assert.Equal(t, 1, exchanges, "the exchanged token is reused")
	assert.Equal(t, 2, mints)
	assert.Zero(t, seen, "minting reaches no devnet service")
	assert.Equal(t, "https://auth.heze-devnet-2.ethpandaops.io/authentik/token", upstream.mints[0].URL.String(),
		"the query string never reaches the authenticatoor")
	assert.Equal(t, "Bearer devnet-at-1", upstream.mints[0].Header.Get("Authorization"))
}

func TestDevnetTokenNeverReturnsAnotherCallersToken(t *testing.T) {
	upstream := &devnetUpstream{}
	h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, upstream)

	require.Equal(t, http.StatusOK, serveDevnet(h, http.MethodGet, "/devnet/spamoor/dev-1/api/spammers").Code,
		"the relay caches jwt-1 for the core caller on dev-1")

	member := decodeDevnetToken(t, serveDevnetAs(h, memberCaller, http.MethodPost, "/devnet/token/dev-1"))
	core := decodeDevnetToken(t, serveDevnet(h, http.MethodPost, "/devnet/token/dev-1"))

	rec := serveDevnetAs(h, outsiderCaller, http.MethodPost, "/devnet/token/dev-1")
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.NotContains(t, rec.Body.String(), "jwt-")

	assert.Equal(t, "jwt-2", member.Token)
	assert.Equal(t, "jwt-3", core.Token, "not the token the relay cached")

	require.Len(t, upstream.exchanges, 3)
	assert.Equal(t, coreCaller, upstream.exchanges[0].Get("client_assertion"))
	assert.Equal(t, memberCaller, upstream.exchanges[1].Get("client_assertion"))
	assert.Equal(t, outsiderCaller, upstream.exchanges[2].Get("client_assertion"))

	require.Len(t, upstream.mints, 3)
	assert.Equal(t, "Bearer devnet-at-2", upstream.mints[1].Header.Get("Authorization"), "minted with the member's own exchange")
	assert.Equal(t, "Bearer devnet-at-1", upstream.mints[2].Header.Get("Authorization"))
}

func TestDevnetTokenRejectsRequestsBeforeAcquiringAnything(t *testing.T) {
	tests := []struct {
		name, method, target, caller string
		cfg                          DevnetConfig
		status                       int
		message                      string
	}{
		{"GET", http.MethodGet, "/devnet/token/dev-1", coreCaller, DevnetConfig{Identity: testIdentity()}, http.StatusMethodNotAllowed, "takes POST"},
		{"dotted label", http.MethodPost, "/devnet/token/evil.example.com", coreCaller, DevnetConfig{Identity: testIdentity()}, http.StatusBadRequest, "invalid devnet label"},
		{"label with port", http.MethodPost, "/devnet/token/dev-1:443", coreCaller, DevnetConfig{Identity: testIdentity()}, http.StatusBadRequest, "invalid devnet label"},
		{"userinfo", http.MethodPost, "/devnet/token/me@evil", coreCaller, DevnetConfig{Identity: testIdentity()}, http.StatusBadRequest, "invalid devnet label"},
		{"encoded traversal", http.MethodPost, "/devnet/token/..%2Fevil", coreCaller, DevnetConfig{Identity: testIdentity()}, http.StatusBadRequest, "invalid devnet label"},
		{"extra segment", http.MethodPost, "/devnet/token/dev-1/admin", coreCaller, DevnetConfig{Identity: testIdentity()}, http.StatusBadRequest, "invalid devnet label"},
		{"encoded newline", http.MethodPost, "/devnet/token/dev-1%0Ahost", coreCaller, DevnetConfig{Identity: testIdentity()}, http.StatusBadRequest, "invalid devnet label"},
		{"empty label", http.MethodPost, "/devnet/token/", coreCaller, DevnetConfig{Identity: testIdentity()}, http.StatusBadRequest, "invalid devnet label"},
		{"uppercase label", http.MethodPost, "/devnet/token/Dev-1", coreCaller, DevnetConfig{Identity: testIdentity()}, http.StatusBadRequest, "invalid devnet label"},
		{"leading hyphen", http.MethodPost, "/devnet/token/-dev", coreCaller, DevnetConfig{Identity: testIdentity()}, http.StatusBadRequest, "invalid devnet label"},
		{"label longer than DNS allows", http.MethodPost, "/devnet/token/" + strings.Repeat("a", 64), coreCaller, DevnetConfig{Identity: testIdentity()}, http.StatusBadRequest, "invalid devnet label"},
		{"no identity configured", http.MethodPost, "/devnet/token/dev-1", coreCaller, DevnetConfig{}, http.StatusNotFound, "no devnet identity exchange"},
		{"no caller token", http.MethodPost, "/devnet/token/dev-1", "", DevnetConfig{Identity: testIdentity()}, http.StatusForbidden, "no caller token"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream := &devnetUpstream{}
			rec := serveDevnetAs(newTestDevnetHandler(tt.cfg, upstream), tt.caller, tt.method, tt.target)

			assert.Equal(t, tt.status, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), tt.message)
			assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))

			if tt.status == http.StatusMethodNotAllowed {
				assert.Equal(t, http.MethodPost, rec.Header().Get("Allow"))
			}

			exchanges, mints, seen := upstream.counts()
			assert.Zero(t, exchanges+mints+seen, "nothing is acquired or relayed")
		})
	}
}

func TestDevnetTokenAnswersRefusalsAndFailuresWithoutAToken(t *testing.T) {
	devnet := func(status int) *devnetUpstream {
		return &devnetUpstream{mintStatus: map[string]int{"auth.dev-1.ethpandaops.io": status}}
	}
	answers := func(token string, expr int64) *devnetUpstream {
		body, _ := json.Marshal(map[string]any{"token": token, "user": "alice@example.com", "expr": expr})

		return &devnetUpstream{mintBody: map[string]string{"auth.dev-1.ethpandaops.io": string(body)}}
	}
	later := time.Now().Add(30 * time.Minute)

	tests := []struct {
		name     string
		upstream *devnetUpstream
		caller   string
		status   int
		message  string
	}{
		{"idp refuses the caller", &devnetUpstream{}, outsiderCaller, http.StatusForbidden, "refused the devnet token exchange (invalid_grant)"},
		{"no grant on the devnet", devnet(http.StatusForbidden), coreCaller, http.StatusForbidden, "no access group in the devnet's grants"},
		{"devnet without bearer support", devnet(http.StatusNotFound), coreCaller, http.StatusForbidden, "predates bearer support"},
		{"login wall", devnet(http.StatusFound), coreCaller, http.StatusForbidden, "redirected /authentik/token to a login page"},
		{"devnet does not trust the IdP application", devnet(http.StatusUnauthorized), coreCaller, http.StatusForbidden, "does not trust this IdP application"},
		{"authenticatoor error", devnet(http.StatusInternalServerError), coreCaller, http.StatusBadGateway, "returned HTTP 500"},
		{"authenticatoor rate limited", devnet(http.StatusTooManyRequests), coreCaller, http.StatusBadGateway, "rate limited"},
		{"idp error", &devnetUpstream{exchangeError: http.StatusBadGateway}, coreCaller, http.StatusBadGateway, "token exchange"},
		{"no token", answers("", later.Unix()), coreCaller, http.StatusBadGateway, "invalid token response"},
		{"token with a line break", answers("jwt-x\r\nX-Injected: 1", later.Unix()), coreCaller, http.StatusBadGateway, "invalid token response"},
		{"token with a space", answers("jwt-x y", later.Unix()), coreCaller, http.StatusBadGateway, "invalid token response"},
		{"expired token", answers("jwt-x", time.Now().Add(-time.Minute).Unix()), coreCaller, http.StatusBadGateway, "invalid token response"},
		{"token about to expire", answers("jwt-x", time.Now().Add(30*time.Second).Unix()), coreCaller, http.StatusBadGateway, "invalid token response"},
		{"expiry in milliseconds", answers("jwt-x", later.UnixMilli()), coreCaller, http.StatusBadGateway, "minting devnet token"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestDevnetHandler(DevnetConfig{Identity: testIdentity()}, tt.upstream)

			rec := serveDevnetAs(h, tt.caller, http.MethodPost, "/devnet/token/dev-1")
			assert.Equal(t, tt.status, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.message)
			assert.NotContains(t, rec.Header().Get("Content-Type"), "json")

			for _, secret := range []string{"devnet-at-", "jwt-", tt.caller} {
				assert.NotContains(t, rec.Body.String(), secret)
			}

			assert.Empty(t, tt.upstream.seen)
		})
	}
}

func TestDevnetTokenNeverLogsTokens(t *testing.T) {
	var logs bytes.Buffer

	log := logrus.New()
	log.SetOutput(&logs)
	log.SetLevel(logrus.TraceLevel)

	upstream := &devnetUpstream{mintStatus: map[string]int{"auth.broken.ethpandaops.io": http.StatusInternalServerError}}
	h := newDevnetHandler(log, DevnetConfig{Services: []string{"spamoor"}, Identity: testIdentity()}, upstream)

	assert.Equal(t, http.StatusOK, serveDevnet(h, http.MethodPost, "/devnet/token/dev-1").Code)
	assert.Equal(t, http.StatusBadGateway, serveDevnet(h, http.MethodPost, "/devnet/token/broken").Code)
	assert.Equal(t, http.StatusForbidden, serveDevnetAs(h, outsiderCaller, http.MethodPost, "/devnet/token/dev-1").Code)

	assert.Contains(t, logs.String(), "Minting a devnet token failed")

	for _, secret := range []string{coreCaller, outsiderCaller, "devnet-at-", "jwt-"} {
		assert.NotContains(t, logs.String(), secret)
	}
}

func TestDevnetRoute(t *testing.T) {
	for path, want := range map[string]string{
		"/devnet/spamoor/dev-1/api/spammers": "spamoor",
		"/devnet/token/dev-1":                DevnetTokenRoute,
		"/devnet/token":                      DevnetTokenRoute,
		"/devnet/":                           "",
		"/devnet":                            "",
	} {
		assert.Equal(t, want, DevnetRoute(path), path)
	}

	label, ok := ParseDevnetTokenPath("/devnet/token/dev-1")
	assert.True(t, ok)
	assert.Equal(t, "dev-1", label)

	for _, path := range []string{"/devnet/token", "/devnet/tokens/dev-1", "/devnet/spamoor/token/dev-1"} {
		_, ok := ParseDevnetTokenPath(path)
		assert.False(t, ok, path)
	}
}
