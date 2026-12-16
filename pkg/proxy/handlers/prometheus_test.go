package handlers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPrometheusHandlerProxiesViaRewrite verifies the Rewrite-based reverse proxy
// (which replaced the deprecated Director) forwards requests to the upstream
// correctly: the target Host is set, X-Forwarded-* headers are populated, the
// inbound Authorization is stripped and replaced with configured basic auth, and
// the /prometheus path prefix is stripped while the query is preserved.
func TestPrometheusHandlerProxiesViaRewrite(t *testing.T) {
	var got struct {
		host, path, rawQuery, auth, xff, xfProto, xfHost string
	}

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.host = r.Host
		got.path = r.URL.Path
		got.rawQuery = r.URL.RawQuery
		got.auth = r.Header.Get("Authorization")
		got.xff = r.Header.Get("X-Forwarded-For")
		got.xfProto = r.Header.Get("X-Forwarded-Proto")
		got.xfHost = r.Header.Get("X-Forwarded-Host")

		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "backend-ok")
	}))
	defer backend.Close()

	backendURL, err := url.Parse(backend.URL)
	require.NoError(t, err)

	h := NewPrometheusHandler(logrus.New(), []PrometheusConfig{{
		Name:     "primary",
		URL:      backend.URL,
		Username: "user",
		Password: "pass",
	}})

	req := httptest.NewRequest(http.MethodGet, "/prometheus/api/v1/query?q=up", nil)
	req.Header.Set(DatasourceHeader, "primary")
	req.Header.Set("Authorization", "Bearer sandbox-token") // should be stripped/replaced
	req.RemoteAddr = "203.0.113.7:12345"

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	res := rec.Result()
	defer func() { _ = res.Body.Close() }()

	body, _ := io.ReadAll(res.Body)

	require.Equal(t, http.StatusOK, res.StatusCode, "proxy should return the backend status")
	assert.Equal(t, "backend-ok", string(body))

	// /prometheus prefix stripped, rest of the path and the query preserved.
	assert.Equal(t, "/api/v1/query", got.path)
	assert.Equal(t, "q=up", got.rawQuery)

	// Host rewritten to the upstream target (pr.Out.Host = pr.Out.URL.Host).
	assert.Equal(t, backendURL.Host, got.host)

	// Inbound bearer token stripped; configured basic auth applied.
	assert.NotEqual(t, "Bearer sandbox-token", got.auth)
	assert.True(t, strings.HasPrefix(got.auth, "Basic "), "expected basic auth, got %q", got.auth)

	// SetXForwarded populated the forwarding headers.
	assert.Equal(t, "203.0.113.7", got.xff)
	assert.NotEmpty(t, got.xfProto)
	assert.NotEmpty(t, got.xfHost)
}

func TestPrometheusHandlerForwardsOnlyReadEndpoints(t *testing.T) {
	t.Parallel()

	assertReadEndpoints(t, func(url string) http.Handler {
		return NewPrometheusHandler(logrus.New(), []PrometheusConfig{{Name: "ds", URL: url}})
	}, "/prometheus", []readEndpointCase{
		{method: http.MethodGet, path: "/api/v1/query?query=up", forward: true},
		{method: http.MethodPost, path: "/api/v1/query", body: "query=up", forward: true},
		{method: http.MethodGet, path: "/api/v1/query_range?query=up&start=0&end=1&step=1", forward: true},
		{method: http.MethodPost, path: "/api/v1/query_range", body: "query=up", forward: true},
		{method: http.MethodGet, path: "/api/v1/series?match[]=up", forward: true},
		{method: http.MethodPost, path: "/api/v1/series", body: "match[]=up", forward: true},
		{method: http.MethodGet, path: "/api/v1/labels", forward: true},
		{method: http.MethodPost, path: "/api/v1/labels", forward: true},
		{method: http.MethodGet, path: "/api/v1/label/job/values", forward: true},
		{method: http.MethodGet, path: "/api/v1/metadata", forward: true},
		{method: http.MethodGet, path: "/api/v1/status/buildinfo", forward: true},
		{method: http.MethodPost, path: "/api/v1/write", body: "x"},
		{method: http.MethodPost, path: "/api/v1/otlp/v1/metrics", body: "x"},
		{method: http.MethodPost, path: "/api/v1/read", body: "x"},
		{method: http.MethodPost, path: "/api/v1/admin/tsdb/delete_series?match[]=up"},
		{method: http.MethodPut, path: "/api/v1/admin/tsdb/snapshot"},
		{method: http.MethodPost, path: "/-/quit"},
		{method: http.MethodPost, path: "/-/reload"},
		{method: http.MethodGet, path: "/api/v1/status/config"},
		{method: http.MethodGet, path: "/api/v1/targets"},
		{method: http.MethodDelete, path: "/api/v1/query"},
		{method: http.MethodPut, path: "/api/v1/query"},
		{method: http.MethodPost, path: "/api/v1/metadata"},
		{method: http.MethodPost, path: "/api/v1/label/job/values"},
		{method: http.MethodGet, path: "/api/v1/label/../values"},
		{method: http.MethodGet, path: "/api/v1/label/a%2Fb/values"},
		{method: http.MethodGet, path: "/api/v1/query/"},
		{method: http.MethodGet, path: "/"},
	})
}

type readEndpointCase struct {
	method, path, body string
	forward            bool
}

func assertReadEndpoints(t *testing.T, newHandler func(url string) http.Handler, prefix string, cases []readEndpointCase) {
	t.Helper()

	var mu sync.Mutex
	var forwarded []string

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		forwarded = append(forwarded, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(backend.Close)

	handler := newHandler(backend.URL)

	for _, tc := range cases {
		mu.Lock()
		forwarded = nil
		mu.Unlock()

		req := httptest.NewRequest(tc.method, prefix+tc.path, strings.NewReader(tc.body))
		req.Header.Set(DatasourceHeader, "ds")
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		mu.Lock()
		reached := len(forwarded) > 0
		mu.Unlock()

		assert.Equal(t, tc.forward, reached, "%s %s", tc.method, tc.path)
		if tc.forward {
			assert.Equal(t, http.StatusOK, rec.Code, "%s %s", tc.method, tc.path)
		} else {
			assert.Equal(t, http.StatusForbidden, rec.Code, "%s %s", tc.method, tc.path)
		}
	}
}
