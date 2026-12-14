package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/sirupsen/logrus"
)

func TestRouterPrimaryIsFirstExternalProxy(t *testing.T) {
	t.Parallel()

	log := logrus.New()
	log.SetOutput(io.Discard)

	local := &fakeRouterClient{
		url:       "http://local.example",
		token:     "local-token",
		embedding: true,
		model:     "local-model",
	}
	hosted := &fakeRouterClient{
		url:       "https://hosted.example",
		token:     "hosted-token",
		embedding: true,
		model:     "hosted-model",
	}

	router := NewRouter(log, []ClientRoute{
		{Name: "local", Client: local, Local: true},
		{Name: "hosted", Client: hosted},
	})

	if router.Primary() != hosted {
		t.Fatalf("Primary() = %#v, want hosted client", router.Primary())
	}
	if got := router.URL(); got != "https://hosted.example" {
		t.Fatalf("URL() = %q, want hosted URL", got)
	}
	if got := router.RegisterToken(); got != "hosted-token" {
		t.Fatalf("RegisterToken() = %q, want hosted token", got)
	}
	if !router.EmbeddingAvailable() {
		t.Fatalf("EmbeddingAvailable() = false, want true from hosted primary")
	}
}

func TestRouterWithOnlyLocalProxyHasNoPrimary(t *testing.T) {
	t.Parallel()

	log := logrus.New()
	log.SetOutput(io.Discard)

	local := &fakeRouterClient{
		url:       "http://local.example",
		token:     "local-token",
		embedding: true,
		model:     "local-model",
	}

	router := NewRouter(log, []ClientRoute{
		{Name: "local", Client: local, Local: true},
	})

	if router.Primary() != nil {
		t.Fatalf("Primary() = %#v, want nil", router.Primary())
	}
	if got := router.URL(); got != "" {
		t.Fatalf("URL() = %q, want empty", got)
	}
	if got := router.RegisterToken(); got != "" {
		t.Fatalf("RegisterToken() = %q, want empty", got)
	}
	if router.EmbeddingAvailable() {
		t.Fatalf("EmbeddingAvailable() = true, want false without external primary")
	}
	if err := router.EnsureAuthenticated(context.Background()); err != nil {
		t.Fatalf("EnsureAuthenticated() error = %v, want nil without external primary", err)
	}
}

func TestRouterReady(t *testing.T) {
	t.Parallel()

	log := logrus.New()
	log.SetOutput(io.Discard)

	t.Run("tracks the external primary and ignores locals", func(t *testing.T) {
		t.Parallel()

		hosted := &fakeRouterClient{url: "https://hosted.example"}
		local := &fakeRouterClient{url: "http://local.example", ready: true}

		router := NewRouter(log, []ClientRoute{
			{Name: "hosted", Client: hosted},
			{Name: "local", Client: local, Local: true},
		})

		if router.Ready() {
			t.Fatal("Ready() = true, want false while the primary has not discovered")
		}

		hosted.ready = true
		if !router.Ready() {
			t.Fatal("Ready() = false, want true once the primary has discovered")
		}
	})

	t.Run("local-only requires every local to be ready", func(t *testing.T) {
		t.Parallel()

		first := &fakeRouterClient{url: "http://a.example", ready: true}
		second := &fakeRouterClient{url: "http://b.example"}

		router := NewRouter(log, []ClientRoute{
			{Name: "a", Client: first, Local: true},
			{Name: "b", Client: second, Local: true},
		})

		if router.Ready() {
			t.Fatal("Ready() = true, want false while a local proxy has not discovered")
		}

		second.ready = true
		if !router.Ready() {
			t.Fatal("Ready() = false, want true once all local proxies have discovered")
		}
	})
}

func TestRouterStartsStopsAndDiscoversAllClients(t *testing.T) {
	t.Parallel()

	log := logrus.New()
	log.SetOutput(io.Discard)

	first := &fakeRouterClient{}
	second := &fakeRouterClient{}

	router := NewRouter(log, []ClientRoute{
		{Name: "first", Client: first},
		{Name: "second", Client: second},
	})

	if err := router.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if err := router.Discover(context.Background()); err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	if err := router.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}

	if first.starts != 1 || second.starts != 1 {
		t.Fatalf("starts = (%d, %d), want (1, 1)", first.starts, second.starts)
	}
	if first.discovers != 1 || second.discovers != 1 {
		t.Fatalf("discovers = (%d, %d), want (1, 1)", first.discovers, second.discovers)
	}
	if first.stops != 1 || second.stops != 1 {
		t.Fatalf("stops = (%d, %d), want (1, 1)", first.stops, second.stops)
	}
}

func TestRouterStartContinuesAfterInitialDiscoveryFailure(t *testing.T) {
	t.Parallel()

	log := logrus.New()
	log.SetOutput(io.Discard)

	unreachable := NewClient(log, ClientConfig{
		Name: "hosted",
		URL:  "http://unreachable.proxy",
	}).(*proxyClient)
	unreachable.cfg.DiscoveryInterval = 0
	unreachable.httpClient = &http.Client{Transport: failingRoundTripper{}}

	reachable := &fakeRouterClient{}

	router := NewRouter(log, []ClientRoute{
		{Name: "hosted", Client: unreachable},
		{Name: "local", Client: reachable, Local: true},
	})

	if err := router.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v, want nil when initial discovery fails", err)
	}
	defer func() { _ = router.Stop(context.Background()) }()

	if reachable.starts != 1 {
		t.Fatalf("local proxy started %d times, want 1 even though the hosted proxy failed", reachable.starts)
	}
}

type fakeRouterClient struct {
	url   string
	token string

	embedding bool
	model     string
	ready     bool

	starts    int
	stops     int
	discovers int
}

func (f *fakeRouterClient) Start(_ context.Context) error {
	f.starts++

	return nil
}

func (f *fakeRouterClient) Stop(_ context.Context) error {
	f.stops++

	return nil
}

func (f *fakeRouterClient) URL() string { return f.url }

func (f *fakeRouterClient) RegisterToken() string { return f.token }

func (f *fakeRouterClient) Ready() bool  { return f.ready }
func (f *fakeRouterClient) Invalidate()  {}
func (f *fakeRouterClient) RevokeToken() {}

func (f *fakeRouterClient) EmbeddingAvailable() bool { return f.embedding }
func (f *fakeRouterClient) EmbeddingModel() string   { return "" }

func (f *fakeRouterClient) Discover(_ context.Context) error {
	f.discovers++

	return nil
}

func (f *fakeRouterClient) EnsureAuthenticated(_ context.Context) error { return nil }

var _ Client = (*fakeRouterClient)(nil)

type failingRoundTripper struct{}

func (failingRoundTripper) RoundTrip(_ *http.Request) (*http.Response, error) {
	return nil, errors.New("dial failed")
}
