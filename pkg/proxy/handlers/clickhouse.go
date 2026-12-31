package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
)

const clickHouseReadOnly = "2"

type clickHouseCallerContextKey struct{}

// WithClickHouseCaller names the caller whose ClickHouse sessions a request
// uses. Two callers never share a session, even with the same session_id.
func WithClickHouseCaller(ctx context.Context, caller string) context.Context {
	return context.WithValue(ctx, clickHouseCallerContextKey{}, caller)
}

func clickHouseSessionID(ctx context.Context, sessionID string) string {
	caller, _ := ctx.Value(clickHouseCallerContextKey{}).(string)
	if caller == "" || sessionID == "" {
		return sessionID
	}

	sum := sha256.Sum256([]byte(caller + "\x00" + sessionID))

	return hex.EncodeToString(sum[:])
}

type ClickHouseConfig struct {
	Name        string
	RouteName   string
	Description string
	Host        string
	Port        int
	Database    string
	Username    string
	Password    string
	Secure      bool
	SkipVerify  bool
	Timeout     int
}

type ClickHouseHandler struct {
	log logrus.FieldLogger

	mu       sync.RWMutex
	clusters map[string]*clickhouseCluster
	names    []string
}

type clickhouseCluster struct {
	cfg   ClickHouseConfig
	proxy *httputil.ReverseProxy
}

func NewClickHouseHandler(log logrus.FieldLogger, configs []ClickHouseConfig) *ClickHouseHandler {
	h := &ClickHouseHandler{
		log:      log.WithField("handler", "clickhouse"),
		clusters: make(map[string]*clickhouseCluster, len(configs)),
	}

	for _, cfg := range configs {
		h.names = appendUniqueName(h.names, cfg.Name)
		h.clusters[handlerRouteName(cfg.Name, cfg.RouteName)] = h.createCluster(cfg)
	}

	return h
}

func (h *ClickHouseHandler) createCluster(cfg ClickHouseConfig) *clickhouseCluster {
	scheme := "https"
	if !cfg.Secure {
		scheme = "http"
	}

	targetURL := &url.URL{
		Scheme: scheme,
		Host:   fmt.Sprintf("%s:%d", cfg.Host, cfg.Port),
	}

	rp := &httputil.ReverseProxy{Transport: newProxyTransport(cfg.SkipVerify)}

	rp.Rewrite = func(pr *httputil.ProxyRequest) {
		pr.SetURL(targetURL)
		pr.SetXForwarded()

		for _, name := range []string{"Authorization", "X-ClickHouse-User", "X-ClickHouse-Key", "X-ClickHouse-Quota"} {
			pr.Out.Header.Del(name)
		}

		if cfg.Username != "" {
			pr.Out.SetBasicAuth(cfg.Username, cfg.Password)
		}

		q := pr.Out.URL.Query()
		for _, name := range []string{"user", "password", "quota_key", "role"} {
			q.Del(name)
		}

		if q.Has("session_id") {
			q.Set("session_id", clickHouseSessionID(pr.In.Context(), q.Get("session_id")))
		}

		if q.Get("database") == "" && cfg.Database != "" {
			q.Set("database", cfg.Database)
		}

		// ClickHouse readonly=2 rejects writes and lets a query change every
		// setting except readonly itself; readonly=1 would also reject the
		// SETTINGS clauses and settings URL parameters that clients send.
		q.Set("readonly", clickHouseReadOnly)

		pr.Out.URL.RawQuery = q.Encode()

		pr.Out.Host = pr.Out.URL.Host

		pr.Out.Header.Del("Host")
	}

	rp.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
		h.log.WithError(err).WithField("datasource", cfg.Name).Error("Proxy error")
		writeError(w, http.StatusBadGateway, "proxy error: %v", err)
	}

	return &clickhouseCluster{
		cfg:   cfg,
		proxy: rp,
	}
}

func (h *ClickHouseHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	datasourceName := r.Header.Get(DatasourceHeader)
	if datasourceName == "" {
		writeError(w, http.StatusBadRequest, "missing %s header", DatasourceHeader)

		return
	}

	h.mu.RLock()
	cluster, ok := h.clusters[datasourceRoute(r, datasourceName)]
	h.mu.RUnlock()

	if !ok {
		writeError(w, http.StatusNotFound, "unknown datasource: %s", datasourceName)

		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/clickhouse")
	if path == "" {
		path = "/"
	}

	r.URL.Path = path

	if cluster.cfg.Timeout > 0 {
		timeoutCtx, cancel := context.WithTimeout(r.Context(), time.Duration(cluster.cfg.Timeout)*time.Second)
		defer cancel()

		r = r.WithContext(timeoutCtx)
	}

	h.log.WithFields(logrus.Fields{
		"datasource": datasourceName,
		"path":       path,
		"method":     r.Method,
	}).Debug("Proxying ClickHouse request")

	cluster.proxy.ServeHTTP(w, r)
}

func (h *ClickHouseHandler) Clusters() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()

	return append([]string(nil), h.names...)
}

func (h *ClickHouseHandler) ClusterConfig(name string) (ClickHouseConfig, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	if cluster, ok := h.clusters[name]; ok {
		return cluster.cfg, true
	}

	for _, cluster := range h.clusters {
		if cluster.cfg.Name == name {
			return cluster.cfg, true
		}
	}

	return ClickHouseConfig{}, false
}

func (h *ClickHouseHandler) AddCluster(cfg ClickHouseConfig) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.names = appendUniqueName(h.names, cfg.Name)
	h.clusters[handlerRouteName(cfg.Name, cfg.RouteName)] = h.createCluster(cfg)
}

func (h *ClickHouseHandler) RemoveCluster(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for routeName, cluster := range h.clusters {
		if cluster.cfg.Name == name {
			delete(h.clusters, routeName)
		}
	}

	h.names = removeName(h.names, name)
}

func (h *ClickHouseHandler) HasCluster(name string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()

	if _, ok := h.clusters[name]; ok {
		return true
	}

	for _, cluster := range h.clusters {
		if cluster.cfg.Name == name {
			return true
		}
	}

	return false
}

func appendUniqueName(names []string, name string) []string {
	for _, existing := range names {
		if existing == name {
			return names
		}
	}

	return append(names, name)
}

func removeName(names []string, name string) []string {
	for i, existing := range names {
		if existing == name {
			return append(names[:i], names[i+1:]...)
		}
	}

	return names
}
