package handlers

import (
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/sirupsen/logrus"
)

var validSegment = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$|^[a-z0-9]$`)

type EthNodeConfig struct {
	Username string
	Password string
}

type EthNodeHandler struct {
	log    logrus.FieldLogger
	cfg    EthNodeConfig
	mu     sync.RWMutex
	proxes map[string]*httputil.ReverseProxy
}

func NewEthNodeHandler(log logrus.FieldLogger, cfg EthNodeConfig) *EthNodeHandler {
	return &EthNodeHandler{
		log:    log.WithField("handler", "ethnode"),
		cfg:    cfg,
		proxes: make(map[string]*httputil.ReverseProxy, 16),
	}
}

func (h *EthNodeHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	var mode string

	switch {
	case strings.HasPrefix(path, "/beacon/"):
		mode = "beacon"
		path = strings.TrimPrefix(path, "/beacon/")
	case strings.HasPrefix(path, "/execution/"):
		mode = "execution"
		path = strings.TrimPrefix(path, "/execution/")
	default:
		http.Error(w, "invalid path: must start with /beacon/ or /execution/", http.StatusBadRequest)

		return
	}

	parts := strings.SplitN(path, "/", 3)
	if len(parts) < 2 {
		http.Error(w, "invalid path: must include /{network}/{instance}/...", http.StatusBadRequest)

		return
	}

	network := parts[0]
	instance := parts[1]

	rest := "/"
	if len(parts) == 3 && parts[2] != "" {
		rest = "/" + parts[2]
	}

	if !validSegment.MatchString(network) {
		http.Error(w, "invalid network name: must match [a-z0-9-]", http.StatusBadRequest)

		return
	}

	if !validSegment.MatchString(instance) {
		http.Error(w, "invalid instance name: must match [a-z0-9-]", http.StatusBadRequest)

		return
	}

	host := ethNodeUpstreamHost(mode, network, instance)

	proxy := h.getOrCreateProxy(host)

	r.URL.Path = rest

	h.log.WithFields(logrus.Fields{
		"mode":     mode,
		"network":  network,
		"instance": instance,
		"path":     rest,
		"method":   r.Method,
		"upstream": host,
	}).Debug("Proxying ethnode request")

	proxy.ServeHTTP(w, r)
}

func ethNodeUpstreamHost(mode, network, instance string) string {
	switch mode {
	case "beacon":
		if instance == "lb" {
			return fmt.Sprintf("bn.%s.ethpandaops.io", network)
		}

		return fmt.Sprintf("bn-%s.srv.%s.ethpandaops.io", instance, network)
	case "execution":
		if instance == "lb" {
			return fmt.Sprintf("rpc.%s.ethpandaops.io", network)
		}

		return fmt.Sprintf("rpc-%s.srv.%s.ethpandaops.io", instance, network)
	default:
		return ""
	}
}

func (h *EthNodeHandler) getOrCreateProxy(host string) *httputil.ReverseProxy {
	h.mu.RLock()
	proxy, ok := h.proxes[host]
	h.mu.RUnlock()

	if ok {
		return proxy
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if proxy, ok = h.proxes[host]; ok {
		return proxy
	}

	targetURL := &url.URL{
		Scheme: "https",
		Host:   host,
	}

	rp := &httputil.ReverseProxy{Transport: newProxyTransport(false)}

	cfg := h.cfg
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

	rp.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
		h.log.WithError(err).WithField("upstream", host).Error("Proxy error")
		http.Error(w, fmt.Sprintf("proxy error: %v", err), http.StatusBadGateway)
	}

	h.proxes[host] = rp

	return rp
}
