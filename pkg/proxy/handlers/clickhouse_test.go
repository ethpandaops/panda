package handlers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestClickHouseHandlerProxiesViaRewrite verifies the Rewrite-based reverse proxy
// forwards to the target host, injects the default database, preserves the
// original query, strips the /clickhouse prefix, and rewrites auth + X-Forwarded.
func TestClickHouseHandlerProxiesViaRewrite(t *testing.T) {
	var got struct {
		host, path, rawQuery, auth, xff string
	}

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.host = r.Host
		got.path = r.URL.Path
		got.rawQuery = r.URL.RawQuery
		got.auth = r.Header.Get("Authorization")
		got.xff = r.Header.Get("X-Forwarded-For")

		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	defer backend.Close()

	u, err := url.Parse(backend.URL)
	require.NoError(t, err)

	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)

	h := NewClickHouseHandler(logrus.New(), []ClickHouseConfig{{
		Name:     "clickhouse-raw",
		Host:     u.Hostname(),
		Port:     port,
		Secure:   false,
		Database: "default",
		Username: "user",
		Password: "pass",
	}})

	req := httptest.NewRequest(http.MethodGet, "/clickhouse/?query=SELECT+1", nil)
	req.Header.Set(DatasourceHeader, "clickhouse-raw")
	req.Header.Set("Authorization", "Bearer sandbox-token")
	req.RemoteAddr = "203.0.113.9:5555"

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	res := rec.Result()
	defer func() { _ = res.Body.Close() }()

	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, u.Host, got.host)                    // Host rewritten to target
	assert.Equal(t, "/", got.path)                       // /clickhouse prefix stripped
	assert.Contains(t, got.rawQuery, "database=default") // default database injected
	assert.Contains(t, got.rawQuery, "query=SELECT+1")   // original query preserved
	assert.NotEqual(t, "Bearer sandbox-token", got.auth) // inbound bearer stripped
	assert.True(t, strings.HasPrefix(got.auth, "Basic "), "expected basic auth, got %q", got.auth)
	assert.Equal(t, "203.0.113.9", got.xff) // SetXForwarded
}

func TestClickHouseHandlerMutableClusters(t *testing.T) {
	t.Parallel()

	handler := NewClickHouseHandler(logrus.New(), nil)

	if handler.HasCluster("local-kurtosis") {
		t.Fatal("expected local-kurtosis to be absent")
	}

	handler.AddCluster(ClickHouseConfig{
		Name:     "local-kurtosis",
		Host:     "127.0.0.1",
		Port:     18123,
		Database: "otel",
	})

	if !handler.HasCluster("local-kurtosis") {
		t.Fatal("expected local-kurtosis to be present")
	}

	if got := handler.Clusters(); len(got) != 1 || got[0] != "local-kurtosis" {
		t.Fatalf("Clusters() = %v, want [local-kurtosis]", got)
	}

	cfg, ok := handler.ClusterConfig("local-kurtosis")
	if !ok {
		t.Fatal("expected ClusterConfig(local-kurtosis) to exist")
	}
	if cfg.Database != "otel" {
		t.Fatalf("ClusterConfig(local-kurtosis).Database = %q, want otel", cfg.Database)
	}

	handler.RemoveCluster("local-kurtosis")

	if handler.HasCluster("local-kurtosis") {
		t.Fatal("expected local-kurtosis to be removed")
	}

	if got := handler.Clusters(); len(got) != 0 {
		t.Fatalf("Clusters() after removal = %v, want empty", got)
	}
}

func TestClickHouseHandlerConcurrentMutationAndServe(t *testing.T) {
	t.Parallel()

	handler := NewClickHouseHandler(logrus.New(), nil)

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()

			for j := 0; j < 100; j++ {
				handler.AddCluster(ClickHouseConfig{
					Name: "local-kurtosis",
					Host: "127.0.0.1",
					Port: 18123,
				})
				_ = handler.HasCluster("local-kurtosis")
				_ = handler.Clusters()
				handler.RemoveCluster("local-kurtosis")
			}
		}()
	}

	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()

			for j := 0; j < 100; j++ {
				req := httptest.NewRequest(http.MethodGet, "/clickhouse", nil)
				req.Header.Set(DatasourceHeader, "missing")
				rec := httptest.NewRecorder()

				handler.ServeHTTP(rec, req)
			}
		}()
	}

	wg.Wait()
}

func TestClickHouseHandlerForcesReadOnly(t *testing.T) {
	t.Parallel()

	var got url.Values

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	u, err := url.Parse(backend.URL)
	require.NoError(t, err)

	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)

	h := NewClickHouseHandler(logrus.New(), []ClickHouseConfig{{Name: "raw", Host: u.Hostname(), Port: port}})

	for _, query := range []string{
		"",
		"?default_format=JSON",
		"?readonly=0",
		"?readonly=0&readonly=1&default_format=JSON",
		"?read%6Fnly=0",
	} {
		req := httptest.NewRequest(http.MethodPost, "/clickhouse/"+query, strings.NewReader("INSERT INTO t VALUES (1)"))
		req.Header.Set(DatasourceHeader, "raw")

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, query)
		assert.Equal(t, []string{"2"}, got["readonly"], query)
	}
}
