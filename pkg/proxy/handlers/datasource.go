package handlers

import (
	"context"
	"net/http"
	"net/http/httputil"
	"regexp"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
)

const DatasourceHeader = "X-Datasource"

type datasourceRouteContextKey struct{}

func WithDatasourceRoute(ctx context.Context, routeName string) context.Context {
	return context.WithValue(ctx, datasourceRouteContextKey{}, routeName)
}

type datasourceProxy struct {
	proxy   *httputil.ReverseProxy
	timeout time.Duration
}

type datasourceHandler struct {
	log         logrus.FieldLogger
	kind        string
	pathPrefix  string
	datasources map[string]*datasourceProxy
	endpoints   *readEndpoints
}

type readEndpoints struct {
	acceptsPost map[string]bool
	labelValues *regexp.Regexp
}

func (e *readEndpoints) allows(method, path string) bool {
	post, ok := e.acceptsPost[path]
	if !ok {
		match := e.labelValues.FindStringSubmatch(path)
		if match == nil || match[1] == "." || match[1] == ".." {
			return false
		}

	}

	return method == http.MethodGet || (post && method == http.MethodPost)
}

func newDatasourceHandler(log logrus.FieldLogger, kind, pathPrefix string) *datasourceHandler {
	return &datasourceHandler{
		log:         log.WithField("handler", kind),
		kind:        kind,
		pathPrefix:  pathPrefix,
		datasources: make(map[string]*datasourceProxy),
	}
}

func (h *datasourceHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	datasourceName := r.Header.Get(DatasourceHeader)
	if datasourceName == "" {
		writeError(w, http.StatusBadRequest, "missing %s header", DatasourceHeader)

		return
	}

	datasource, ok := h.datasources[datasourceRoute(r, datasourceName)]
	if !ok {
		writeError(w, http.StatusNotFound, "unknown datasource: %s", datasourceName)

		return
	}

	if datasource == nil {
		writeError(w, http.StatusInternalServerError, "datasource %s not properly configured", datasourceName)

		return
	}

	path := strings.TrimPrefix(r.URL.Path, h.pathPrefix)
	if path == "" {
		path = "/"
	}

	if h.endpoints != nil && !h.endpoints.allows(r.Method, path) {
		writeError(w, http.StatusForbidden, "%s %s is not a %s read endpoint", r.Method, path, h.kind)

		return
	}

	r.URL.Path = path

	if datasource.timeout > 0 {
		timeoutCtx, cancel := context.WithTimeout(r.Context(), datasource.timeout)
		defer cancel()

		r = r.WithContext(timeoutCtx)
	}

	h.log.WithFields(logrus.Fields{
		"datasource": datasourceName,
		"path":       path,
		"method":     r.Method,
	}).Debugf("Proxying %s request", h.kind)

	datasource.proxy.ServeHTTP(w, r)
}

func (h *datasourceHandler) proxyErrorHandler(datasourceName string) func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, _ *http.Request, err error) {
		h.log.WithError(err).WithField("datasource", datasourceName).Error("Proxy error")
		writeError(w, http.StatusBadGateway, "proxy error: %v", err)
	}
}

func datasourceRoute(r *http.Request, fallback string) string {
	routeName, _ := r.Context().Value(datasourceRouteContextKey{}).(string)
	if routeName == "" {
		return fallback
	}

	return routeName
}

func handlerRouteName(name, routeName string) string {
	if routeName != "" {
		return routeName
	}

	return name
}
