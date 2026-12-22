package handlers

import (
	"net/http"
	"net/http/httputil"
	"net/url"

	"github.com/sirupsen/logrus"
)

type BenchmarkoorConfig struct {
	Name        string
	Description string
	URL         string
	APIKey      string
}

type BenchmarkoorHandler struct {
	*datasourceHandler
}

func NewBenchmarkoorHandler(log logrus.FieldLogger, configs []BenchmarkoorConfig) *BenchmarkoorHandler {
	h := &BenchmarkoorHandler{
		datasourceHandler: newDatasourceHandler(log, "benchmarkoor", "/benchmarkoor"),
	}

	for _, cfg := range configs {
		h.datasources[cfg.Name] = h.createDatasource(cfg)
	}

	return h
}

func (h *BenchmarkoorHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "benchmarkoor proxy access is read-only (GET/HEAD)")

		return
	}

	h.datasourceHandler.ServeHTTP(w, r)
}

func (h *BenchmarkoorHandler) createDatasource(cfg BenchmarkoorConfig) *datasourceProxy {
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

		pr.Out.Header.Del("Cookie")

		if cfg.APIKey != "" {
			pr.Out.Header.Set("Authorization", "Bearer "+cfg.APIKey)
		}

		pr.Out.Host = pr.Out.URL.Host
		pr.Out.Header.Del("Host")
	}

	rp.ErrorHandler = h.proxyErrorHandler(cfg.Name)

	return &datasourceProxy{proxy: rp}
}
