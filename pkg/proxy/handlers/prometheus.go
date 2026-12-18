package handlers

import (
	"net/http/httputil"
	"net/url"
	"regexp"

	"github.com/sirupsen/logrus"
)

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

type PrometheusHandler struct {
	*datasourceHandler
}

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

		pr.Out.Header.Del("Authorization")

		if cfg.Username != "" {
			pr.Out.SetBasicAuth(cfg.Username, cfg.Password)
		}

		pr.Out.Host = pr.Out.URL.Host

		pr.Out.Header.Del("Host")
	}

	rp.ErrorHandler = h.proxyErrorHandler(cfg.Name)

	return &datasourceProxy{proxy: rp}
}
