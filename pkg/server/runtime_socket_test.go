package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRuntimeSocketServesOnlyRuntimeRoutes(t *testing.T) {
	t.Parallel()

	handler := runtimeRoutesOnly(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))

	for path, want := range map[string]int{
		"/api/v1/runtime/operations/clickhouse.query": http.StatusTeapot,
		"/api/v1/workflows/dispatch":                  http.StatusNotFound,
		"/api/v1/build/trigger":                       http.StatusNotFound,
		"/api/v1/runtime/../workflows/dispatch":       http.StatusNotFound,
		"/api/v1/runtime":                             http.StatusNotFound,
	} {
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req.URL.Path = path
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		assert.Equal(t, want, rec.Code, path)
	}
}
