package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sirupsen/logrus"
)

type fakeIssuer struct {
	server    *httptest.Server
	mints     atomic.Int64
	expiresIn int
}

func newFakeIssuer(t *testing.T, expiresIn int) *fakeIssuer {
	t.Helper()

	issuer := &fakeIssuer{expiresIn: expiresIn}

	issuer.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":         issuer.server.URL,
				"token_endpoint": issuer.server.URL + "/token",
			})
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Errorf("parsing token form: %v", err)
			}

			if got := r.PostForm.Get("grant_type"); got != "client_credentials" {
				t.Errorf("grant_type = %q, want client_credentials", got)
			}

			n := issuer.mints.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": fmt.Sprintf("svc-token-%d", n),
				"token_type":   "Bearer",
				"expires_in":   issuer.expiresIn,
			})
		default:
			http.NotFound(w, r)
		}
	}))

	t.Cleanup(issuer.server.Close)

	return issuer
}

func newFakeProxy(t *testing.T, accept func(token string) bool) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/datasources" {
			http.NotFound(w, r)
			return
		}

		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !accept(token) {
			http.Error(w, "invalid token", http.StatusUnauthorized)
			return
		}

		_ = json.NewEncoder(w).Encode(map[string]any{
			"clickhouse": []string{"clickhouse-raw"},
		})
	}))

	t.Cleanup(server.Close)

	return server
}

func newClientCredentialsClient(issuerURL, proxyURL string) *proxyClient {
	c := NewClient(logrus.New(), ClientConfig{
		URL:       proxyURL,
		IssuerURL: issuerURL,
		ClientID:  "panda-proxy",
		AuthMode:  AuthModeClientCredentials,
		Username:  "panda-chat-svc",
		Password:  "app-password",
	})

	return c.(*proxyClient)
}

func TestClientCredentialsTokenIsCachedInMemory(t *testing.T) {
	t.Parallel()

	issuer := newFakeIssuer(t, 3600)
	client := newClientCredentialsClient(issuer.server.URL, "http://unused.test")

	first := client.RegisterToken()
	if first != "svc-token-1" {
		t.Fatalf("RegisterToken() = %q, want svc-token-1", first)
	}

	second := client.RegisterToken()
	if second != first {
		t.Fatalf("expected cached token %q, got %q", first, second)
	}

	if got := issuer.mints.Load(); got != 1 {
		t.Fatalf("expected 1 mint for cached token, got %d", got)
	}
}

func TestClientCredentialsReMintsExpiredToken(t *testing.T) {
	t.Parallel()

	issuer := newFakeIssuer(t, 1)
	client := newClientCredentialsClient(issuer.server.URL, "http://unused.test")

	first := client.RegisterToken()
	second := client.RegisterToken()

	if first == "" || second == "" {
		t.Fatalf("expected tokens, got %q then %q", first, second)
	}

	if first == second {
		t.Fatalf("expected a re-mint across expiry, got the same token %q twice", first)
	}

	if got := issuer.mints.Load(); got != 2 {
		t.Fatalf("expected 2 mints, got %d", got)
	}
}

func TestClientCredentialsDiscoverRetriesOn401(t *testing.T) {
	t.Parallel()

	issuer := newFakeIssuer(t, 3600)

	proxy := newFakeProxy(t, func(token string) bool {
		return token == "svc-token-2"
	})

	client := newClientCredentialsClient(issuer.server.URL, proxy.URL)

	if got := client.RegisterToken(); got != "svc-token-1" {
		t.Fatalf("RegisterToken() = %q, want svc-token-1", got)
	}

	if err := client.Discover(context.Background()); err != nil {
		t.Fatalf("Discover failed after re-mint retry: %v", err)
	}

	if got := issuer.mints.Load(); got != 2 {
		t.Fatalf("expected 2 mints (initial + retry), got %d", got)
	}

	if !client.Ready() {
		t.Fatal("client is not ready after the retried discovery succeeded")
	}
}

func TestClientCredentialsDiscoverFailsWhenRetryRejected(t *testing.T) {
	t.Parallel()

	issuer := newFakeIssuer(t, 3600)

	proxy := newFakeProxy(t, func(string) bool { return false })

	client := newClientCredentialsClient(issuer.server.URL, proxy.URL)

	err := client.Discover(context.Background())
	if err == nil {
		t.Fatal("expected Discover to fail when the proxy rejects all tokens")
	}

	if got := issuer.mints.Load(); got != 2 {
		t.Fatalf("expected exactly 2 mints (no retry loop), got %d", got)
	}
}

func TestReadyFlipsAfterSuccessfulDiscovery(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/datasources" {
			http.NotFound(w, r)
			return
		}

		_ = json.NewEncoder(w).Encode(map[string]any{"clickhouse": []string{"xatu"}})
	}))
	t.Cleanup(srv.Close)

	client := NewClient(logrus.New(), ClientConfig{URL: srv.URL}).(*proxyClient)

	if client.Ready() {
		t.Fatal("Ready() should be false before the first discovery")
	}

	if err := client.Discover(context.Background()); err != nil {
		t.Fatalf("Discover error = %v", err)
	}

	if !client.Ready() {
		t.Fatal("Ready() should be true after a successful discovery")
	}
}

func TestReadyTrueWhenBlockedOnAuth(t *testing.T) {
	t.Parallel()

	issuer := newFakeIssuer(t, 3600)
	proxy := newFakeProxy(t, func(string) bool { return false })

	client := newClientCredentialsClient(issuer.server.URL, proxy.URL)

	if client.Ready() {
		t.Fatal("Ready() should be false before any discovery attempt")
	}

	if err := client.Discover(context.Background()); err == nil {
		t.Fatal("expected discovery to fail with authentication required")
	}

	if !client.Ready() {
		t.Fatal("Ready() should be true when discovery is blocked waiting for auth")
	}
}
