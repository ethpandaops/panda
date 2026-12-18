package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

type fakePublishedPortResolver struct {
	host  string
	port  int
	err   error
	calls []int
}

func (f *fakePublishedPortResolver) Resolve(ctx context.Context, hostPort int, probe publishedPortProbe) (string, int, error) {
	f.calls = append(f.calls, hostPort)

	if f.err != nil {
		return "", 0, f.err
	}

	if err := probe(ctx, f.host, f.port); err != nil {
		return "", 0, err
	}

	return f.host, f.port, nil
}

func TestAutodiscoverFallsBackToPublishedPortResolver(t *testing.T) {
	fakeClickHouse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ping" {
			_, _ = w.Write([]byte("Ok."))

			return
		}

		_, _ = w.Write([]byte("1\n"))
	}))
	defer fakeClickHouse.Close()

	wantHost, wantPort := clickHouseAutodiscoverTestAddress(t, fakeClickHouse)

	entry := ClickHouseClusterConfig{
		BaseDatasourceConfig: BaseDatasourceConfig{Name: "local-kurtosis"},
		Host:                 "127.0.0.1",
		Port:                 1,
		Database:             "otel",
		Autodiscover:         true,
	}

	resolver := &fakePublishedPortResolver{err: errPublishedPortNotFound}
	srv := &server{
		log:                      logrus.New(),
		clickhouseHandler:        handlers.NewClickHouseHandler(logrus.New(), nil),
		autodiscoverHTTPClient:   fakeClickHouse.Client(),
		autodiscoverPortResolver: resolver,
		staticClickHouseNames:    map[string]struct{}{},
		dynamicClickHouseNames:   map[string]struct{}{},
		staticAutodiscoverWarns:  map[string]struct{}{},
	}

	present := false

	srv.reconcileClickHouseAutodiscover(t.Context(), entry, &present)
	if present {
		t.Fatal("expected datasource to stay absent while nothing publishes the port")
	}

	resolver.host, resolver.port, resolver.err = wantHost, wantPort, nil

	srv.reconcileClickHouseAutodiscover(t.Context(), entry, &present)
	if !present {
		t.Fatal("expected datasource to become present through the resolver")
	}

	if len(resolver.calls) != 2 || resolver.calls[1] != 1 {
		t.Fatalf("resolver calls = %v", resolver.calls)
	}

	if got := srv.autodiscoveredClickHouseTarget("local-kurtosis"); got != fakeClickHouse.URL {
		t.Fatalf("target = %q, want %q", got, fakeClickHouse.URL)
	}
}
