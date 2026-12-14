package handlers

import (
	"net/http/httputil"
	"net/url"
	"regexp"

	"github.com/sirupsen/logrus"
)

// PrometheusConfig holds Prometheus proxy configuration for a single datasource.
type PrometheusConfig struct {
	Name        string
	RouteName   string
	Description string
	URL         string
	Username    string
	Password    string
}

var prometheusReadEndpoints = &readEndpoints{
	acceptsPost: map[string]bool{
		"/api/v1/query":            true,
		"/api/v1/query_range":      true,
		"/api/v1/series":           true,
		"/api/v1/labels":           true,
		"/api/v1/metadata":         false,
		"/api/v1/status/buildinfo": false,
	},
	labelValues: regexp.MustCompile(`^/api/v1/label/([^/]+)/values$`),
}

// PrometheusHandler handles requests to Prometheus datasources.
// The datasource is specified via the X-Datasource header.
type PrometheusHandler struct {
	*datasourceHandler
}

// NewPrometheusHandler creates a new Prometheus handler.
func NewPrometheusHandler(log logrus.FieldLogger, configs []PrometheusConfig) *PrometheusHandler {
	h := &PrometheusHandler{
		datasourceHandler: newDatasourceHandler(log, "prometheus", "/prometheus"),
	}
	h.endpoints = prometheusReadEndpoints

	for _, cfg := range configs {
		h.datasources[handlerRouteName(cfg.Name, cfg.RouteName)] = h.createDatasource(cfg)
	}

	return h
}

func (h *PrometheusHandler) createDatasource(cfg PrometheusConfig) *datasourceProxy {
	targetURL, err := url.Parse(cfg.URL)
	if err != nil {
		h.log.WithError(err).WithField("datasource", cfg.Name).Error("Failed to parse URL")

		return nil
	}

	rp := &httputil.ReverseProxy{Transport: newProxyTransport(false)}

	rp.Rewrite = func(pr *httputil.ProxyRequest) {
		pr.SetURL(targetURL)
		pr.SetXForwarded()

		// Remove the caller's Authorization header (Bearer token) before adding our own.
		pr.Out.Header.Del("Authorization")

		// Add basic auth if configured.
		if cfg.Username != "" {
			pr.Out.SetBasicAuth(cfg.Username, cfg.Password)
		}

		// Set the outbound Host to the target host. SetURL only sets URL.Host,
		// but Go's http.Client uses req.Host for the Host header when sending requests.
		pr.Out.Host = pr.Out.URL.Host

		// Also delete any existing Host header to avoid conflicts.
		pr.Out.Header.Del("Host")
	}

	rp.ErrorHandler = h.proxyErrorHandler(cfg.Name)

	return &datasourceProxy{proxy: rp}
}
