package proxy

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

const (
	proxyMetricsNamespace = "panda"
	proxyMetricsSubsystem = "proxy"
)

var (
	ProxyRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: proxyMetricsNamespace,
			Subsystem: proxyMetricsSubsystem,
			Name:      "requests_total",
			Help:      "Total number of proxy requests",
		},
		[]string{"datasource_type", "datasource", "method", "status_code"},
	)

	ProxyRequestDurationSeconds = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: proxyMetricsNamespace,
			Subsystem: proxyMetricsSubsystem,
			Name:      "request_duration_seconds",
			Help:      "Duration of proxy requests in seconds",
			Buckets:   []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300},
		},
		[]string{"datasource_type", "datasource", "method"},
	)

	ProxyResponseSizeBytes = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: proxyMetricsNamespace,
			Subsystem: proxyMetricsSubsystem,
			Name:      "response_size_bytes",
			Help:      "Size of proxy responses in bytes",
			Buckets:   prometheus.ExponentialBuckets(100, 10, 8),
		},
		[]string{"datasource_type"},
	)

	ProxyActiveRequests = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: proxyMetricsNamespace,
			Subsystem: proxyMetricsSubsystem,
			Name:      "active_requests",
			Help:      "Number of currently active proxy requests",
		},
		[]string{"datasource_type"},
	)

	ProxyRateLimitRejectionsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: proxyMetricsNamespace,
			Subsystem: proxyMetricsSubsystem,
			Name:      "rate_limit_rejections_total",
			Help:      "Total number of rate limit rejections",
		},
		[]string{"datasource_type"},
	)
)

var (
	EmbeddingRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: proxyMetricsNamespace,
			Subsystem: proxyMetricsSubsystem,
			Name:      "embedding_requests_total",
			Help:      "Total number of embedding API calls to the upstream provider",
		},
		[]string{"status"},
	)

	EmbeddingRequestDurationSeconds = prometheus.NewHistogram(
		prometheus.HistogramOpts{
			Namespace: proxyMetricsNamespace,
			Subsystem: proxyMetricsSubsystem,
			Name:      "embedding_request_duration_seconds",
			Help:      "Duration of embedding API calls in seconds",
			Buckets:   []float64{0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120},
		},
	)

	EmbeddingTokensTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: proxyMetricsNamespace,
			Subsystem: proxyMetricsSubsystem,
			Name:      "embedding_tokens_total",
			Help:      "Total number of tokens consumed by the embedding API",
		},
		[]string{"type"},
	)

	EmbeddingCostUSD = prometheus.NewCounter(
		prometheus.CounterOpts{
			Namespace: proxyMetricsNamespace,
			Subsystem: proxyMetricsSubsystem,
			Name:      "embedding_cost_usd",
			Help:      "Estimated cumulative cost in USD for embedding API calls",
		},
	)

	EmbeddingItemsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: proxyMetricsNamespace,
			Subsystem: proxyMetricsSubsystem,
			Name:      "embedding_items_total",
			Help:      "Total embedding items processed, by source",
		},
		[]string{"source"},
	)
)

func init() {
	prometheus.MustRegister(
		ProxyRequestsTotal,
		ProxyRequestDurationSeconds,
		ProxyResponseSizeBytes,
		ProxyActiveRequests,
		ProxyRateLimitRejectionsTotal,
		EmbeddingRequestsTotal,
		EmbeddingRequestDurationSeconds,
		EmbeddingTokensTotal,
		EmbeddingCostUSD,
		EmbeddingItemsTotal,
	)
}

func (s *server) metricsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		dsType := extractDatasourceType(r.URL.Path)
		ds := s.metricsDatasourceLabel(dsType, r.Header.Get(handlers.DatasourceHeader))

		method := r.Method

		activeGauge := ProxyActiveRequests.WithLabelValues(dsType)
		activeGauge.Inc()
		defer activeGauge.Dec()

		mrw := &responseCapture{
			ResponseWriter: w,
			statusCode:     http.StatusOK,
		}

		next.ServeHTTP(mrw, r)

		duration := time.Since(start).Seconds()
		statusCode := strconv.Itoa(mrw.statusCode)

		ProxyRequestsTotal.WithLabelValues(
			dsType, ds, method, statusCode,
		).Inc()
		ProxyRequestDurationSeconds.WithLabelValues(
			dsType, ds, method,
		).Observe(duration)
		ProxyResponseSizeBytes.WithLabelValues(
			dsType,
		).Observe(float64(mrw.bytesWritten))
	})
}

func (s *server) metricsDatasourceLabel(dsType, candidate string) string {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return "default"
	}

	switch dsType {
	case "clickhouse":
		for _, cfg := range s.cfg.ClickHouse {
			if cfg.Name == candidate {
				return candidate
			}
		}
	case "prometheus":
		for _, cfg := range s.cfg.Prometheus {
			if cfg.Name == candidate {
				return candidate
			}
		}
	case "devnet":
		if s.cfg.DevnetServices != nil {
			for _, svc := range s.cfg.DevnetServices.Services {
				if svc.Name == candidate {
					return candidate
				}
			}
		}
	}

	return "unknown"
}

type responseCapture struct {
	http.ResponseWriter
	statusCode   int
	bytesWritten int
	bodyCapture  *cappedBuffer
}

func (w *responseCapture) WriteHeader(code int) {
	w.statusCode = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *responseCapture) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.bytesWritten += n

	if w.bodyCapture != nil && n > 0 {
		_, _ = w.bodyCapture.Write(b[:n])
	}

	return n, err
}

func (w *responseCapture) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func extractDatasourceType(path string) string {
	trimmed := strings.TrimPrefix(path, "/")

	for _, embedding := range []string{"v2/embedding", "v3/embedding"} {
		if trimmed == embedding || strings.HasPrefix(trimmed, embedding+"/") {
			return "embed"
		}
	}

	if idx := strings.IndexByte(trimmed, '/'); idx > 0 {
		trimmed = trimmed[:idx]
	}

	switch trimmed {
	case "clickhouse":
		return "clickhouse"
	case "prometheus":
		return "prometheus"
	case "beacon", "execution":
		return "ethnode"
	case "benchmarkoor":
		return "benchmarkoor"
	case "github":
		return "github"
	case "workflows":
		return "workflows"
	case "uploads":
		return "uploads"
	case "faucet":
		return "faucet"
	case "devnet":
		return "devnet"
	case "datasources":
		return "datasources"
	case "access":
		return "access"
	case "infrastructure":
		return "infrastructure"
	case "embed":
		return "embed"
	default:
		return "unknown"
	}
}
