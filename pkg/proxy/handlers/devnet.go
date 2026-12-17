package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
	"golang.org/x/sync/singleflight"
)

const (
	devnetTokenSkew = 60 * time.Second

	devnetRefusalTTL = time.Minute

	defaultDevnetDomainSuffix = "ethpandaops.io"

	DefaultDevnetAuthenticatoorProvider = "authentik"

	DevnetIdentityHeader       = "X-Panda-Devnet-Identity"
	DevnetIdentityReasonHeader = "X-Panda-Devnet-Identity-Reason"

	devnetAnonymous = "anonymous"

	clientAssertionTypeJWT = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"

	// DevnetTokenRoute is the first segment of POST /devnet/token/{label}.
	// Each call mints a fresh authenticatoor token for the caller on that
	// devnet and returns it as a DevnetToken; the proxy keeps no copy. A
	// refusal by the IdP or the devnet is a 403, never an anonymous or empty
	// token.
	DevnetTokenRoute = "token"

	maxDNSLabelLength = 63
)

// DevnetToken is the body of a successful POST /devnet/token/{label}.
type DevnetToken struct {
	Token     string    `json:"token"`
	User      string    `json:"user"`
	ExpiresAt time.Time `json:"expires_at"`
}

// DevnetServiceNames are the devnet services the relay can front. Each runs
// at https://{service}.{label}.{suffix} and authorizes writes with a bearer
// JWT minted by the devnet's authenticatoor.
var DevnetServiceNames = []string{"assertoor", "spamoor", "upgradoor"}

var DefaultDevnetIdentityScopes = []string{"openid", "email", "profile", "groups"}

var oauthErrorCode = regexp.MustCompile(`^[a-z_]{1,64}$`)

// bearerToken is RFC 6750's b64token, the syntax of a bearer credential.
var bearerToken = regexp.MustCompile(`^[A-Za-z0-9\-._~+/]+=*$`)

// IsBearerToken reports whether token can be sent as Authorization: Bearer
// <token> as is.
func IsBearerToken(token string) bool {
	return bearerToken.MatchString(token)
}

type DevnetConfig struct {
	Services     []string
	DomainSuffix string
	Identity     *DevnetIdentityConfig
}

type DevnetIdentityConfig struct {
	TokenURL               string
	ClientID               string
	Scopes                 []string
	AuthenticatoorProvider string
}

func (c DevnetConfig) ResolvedSuffix() string {
	if s := strings.TrimSpace(c.DomainSuffix); s != "" {
		return s
	}

	return defaultDevnetDomainSuffix
}

type devnetCred struct {
	token   string
	user    string
	refused string
	expires time.Time
}

type devnetCredCache struct {
	mu      sync.Mutex
	entries map[string]devnetCred
	flight  singleflight.Group
}

func (c *devnetCredCache) get(
	ctx context.Context, key string, acquire func(context.Context) (devnetCred, error),
) (devnetCred, error) {
	c.mu.Lock()
	cred, ok := c.entries[key]
	c.mu.Unlock()

	if ok && time.Now().Before(cred.expires) {
		return cred, nil
	}

	v, err, _ := c.flight.Do(key, func() (any, error) {
		cred, err := acquire(context.WithoutCancel(ctx))
		if err != nil {
			return devnetCred{}, err
		}

		now := time.Now()

		c.mu.Lock()
		defer c.mu.Unlock()

		if c.entries == nil {
			c.entries = make(map[string]devnetCred, 8)
		}

		for k, e := range c.entries {
			if now.After(e.expires) {
				delete(c.entries, k)
			}
		}

		c.entries[key] = cred

		return cred, nil
	})
	if err != nil {
		return devnetCred{}, err
	}

	return v.(devnetCred), nil
}

func (c *devnetCredCache) forget(key string) {
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
}

type devnetRequestKey struct{}

type devnetRequest struct {
	cred    devnetCred
	mintKey string
}

// DevnetHandler proxies requests to devnet service APIs.
// Path format: /devnet/{service}/{label}/api/... where label is the devnet's
// DNS label (e.g. glamsterdam-devnet-8). The upstream is always
// https://{service}.{label}.{suffix}: callers pick a configured service and a
// single DNS label, never a host.
type DevnetHandler struct {
	log        logrus.FieldLogger
	cfg        DevnetConfig
	services   map[string]struct{}
	transport  http.RoundTripper
	authClient *http.Client

	exchanged devnetCredCache
	minted    devnetCredCache

	proxyMu sync.RWMutex
	proxies map[string]*httputil.ReverseProxy
}

func NewDevnetHandler(log logrus.FieldLogger, cfg DevnetConfig) *DevnetHandler {
	return newDevnetHandler(log, cfg, newProxyTransport(false))
}

func newDevnetHandler(log logrus.FieldLogger, cfg DevnetConfig, transport http.RoundTripper) *DevnetHandler {
	services := make(map[string]struct{}, len(cfg.Services))
	for _, name := range cfg.Services {
		services[name] = struct{}{}
	}

	return &DevnetHandler{
		log:       log.WithField("handler", "devnet"),
		cfg:       cfg,
		services:  services,
		transport: transport,
		authClient: &http.Client{
			Transport:     transport,
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		proxies: make(map[string]*httputil.ReverseProxy, 8),
	}
}

func ParseDevnetPath(path string) (service, label, rest string, ok bool) {
	parts := strings.SplitN(strings.TrimPrefix(strings.TrimPrefix(path, "/devnet"), "/"), "/", 3)
	if len(parts) < 3 {
		return "", "", "", false
	}

	return parts[0], parts[1], "/" + parts[2], true
}

// DevnetRoute returns the first segment of a /devnet path: the relayed
// service, or DevnetTokenRoute.
func DevnetRoute(path string) string {
	route, _, _ := strings.Cut(strings.TrimPrefix(path, "/devnet/"), "/")

	return route
}

// ParseDevnetTokenPath returns the label of a /devnet/token/{label} path.
func ParseDevnetTokenPath(path string) (string, bool) {
	return strings.CutPrefix(path, "/devnet/"+DevnetTokenRoute+"/")
}

func (h *DevnetHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if label, ok := ParseDevnetTokenPath(r.URL.Path); ok {
		h.serveToken(w, r, label)

		return
	}

	service, label, rest, ok := ParseDevnetPath(r.URL.Path)
	if !ok {
		http.Error(w, "invalid path: must be /devnet/{service}/{label}/api/...", http.StatusBadRequest)

		return
	}

	if _, configured := h.services[service]; !configured {
		http.Error(w, fmt.Sprintf("devnet service %q is not configured on this proxy", service), http.StatusNotFound)

		return
	}

	if !validSegment.MatchString(label) {
		http.Error(w, "invalid devnet label: must match [a-z0-9-]", http.StatusBadRequest)

		return
	}

	if !strings.HasPrefix(rest, "/api/") || strings.TrimSuffix(rest, "/") != path.Clean(rest) {
		http.Error(w, "invalid path: only /api/ endpoints are proxied", http.StatusBadRequest)

		return
	}

	req, err := h.identityFor(r.Context(), callerToken(r), label)
	if err != nil {
		h.log.WithError(err).WithField("label", label).Warn("Devnet identity acquisition failed")
		http.Error(w, fmt.Sprintf("acquiring devnet identity: %v", err), http.StatusBadGateway)

		return
	}

	host := fmt.Sprintf("%s.%s.%s", service, label, h.cfg.ResolvedSuffix())
	r.URL.Path = rest
	r.URL.RawPath = ""

	h.log.WithFields(logrus.Fields{
		"service":  service,
		"label":    label,
		"path":     rest,
		"method":   r.Method,
		"upstream": host,
		"identity": req.identity(),
	}).Debug("Proxying devnet service request")

	h.proxyFor(host).ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), devnetRequestKey{}, req)))
}

func (h *DevnetHandler) serveToken(w http.ResponseWriter, r *http.Request, label string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "minting a devnet token takes POST", http.StatusMethodNotAllowed)

		return
	}

	if !validSegment.MatchString(label) || len(label) > maxDNSLabelLength {
		http.Error(w, "invalid devnet label: must be a DNS label of [a-z0-9-]", http.StatusBadRequest)

		return
	}

	if h.cfg.Identity == nil {
		http.Error(w, "this proxy has no devnet identity exchange configured", http.StatusNotFound)

		return
	}

	caller := callerToken(r)
	if caller == "" {
		http.Error(w, "the request carried no caller token to mint a devnet token for", http.StatusForbidden)

		return
	}

	cred, err := h.exchanged.get(r.Context(), tokenKey(caller), func(ctx context.Context) (devnetCred, error) {
		return h.exchange(ctx, caller)
	})
	if err == nil && cred.refused == "" {
		cred, err = h.mint(r.Context(), cred.token, label)
	}

	switch {
	case err != nil:
		h.log.WithError(err).WithField("label", label).Warn("Minting a devnet token failed")
		http.Error(w, fmt.Sprintf("minting devnet token: %v", err), http.StatusBadGateway)
	case cred.refused != "":
		http.Error(w, cred.refused, http.StatusForbidden)
	default:
		body, err := json.Marshal(DevnetToken{
			Token:     cred.token,
			User:      cred.user,
			ExpiresAt: cred.expires.Add(devnetTokenSkew).UTC(),
		})
		if err != nil {
			http.Error(w, fmt.Sprintf("minting devnet token: %v", err), http.StatusBadGateway)

			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}
}

func (h *DevnetHandler) identityFor(ctx context.Context, caller, label string) (devnetRequest, error) {
	if h.cfg.Identity == nil {
		return devnetRequest{cred: devnetCred{refused: "this proxy has no devnet identity exchange configured"}}, nil
	}

	if caller == "" {
		return devnetRequest{cred: devnetCred{refused: "the request carried no caller token"}}, nil
	}

	callerKey := tokenKey(caller)

	exchanged, err := h.exchanged.get(ctx, callerKey, func(ctx context.Context) (devnetCred, error) {
		return h.exchange(ctx, caller)
	})
	if err != nil || exchanged.refused != "" {
		return devnetRequest{cred: exchanged}, err
	}

	mintKey := callerKey + "/" + label

	minted, err := h.minted.get(ctx, mintKey, func(ctx context.Context) (devnetCred, error) {
		return h.mint(ctx, exchanged.token, label)
	})
	if err != nil || minted.token == "" {
		return devnetRequest{cred: minted}, err
	}

	return devnetRequest{cred: minted, mintKey: mintKey}, nil
}

func (h *DevnetHandler) exchange(ctx context.Context, caller string) (devnetCred, error) {
	id := h.cfg.Identity
	scopes := id.Scopes

	if len(scopes) == 0 {
		scopes = DefaultDevnetIdentityScopes
	}

	form := url.Values{
		"grant_type":            {"client_credentials"},
		"client_id":             {id.ClientID},
		"client_assertion_type": {clientAssertionTypeJWT},
		"client_assertion":      {caller},
		"scope":                 {strings.Join(scopes, " ")},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, id.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return devnetCred{}, fmt.Errorf("creating token exchange request: %w", err)
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	status, body, err := h.do(req)
	if err != nil {
		return devnetCred{}, fmt.Errorf("token exchange at %s: %w", id.TokenURL, err)
	}

	var payload struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
		Error       string `json:"error"`
	}

	_ = json.Unmarshal(body, &payload)

	switch {
	case status == http.StatusOK:
	case status == http.StatusTooManyRequests:
		return devnetCred{}, fmt.Errorf("token exchange at %s is rate limited (HTTP 429)", id.TokenURL)
	case status >= 400 && status < 500:
		code := payload.Error
		if !oauthErrorCode.MatchString(code) {
			code = "HTTP " + strconv.Itoa(status)
		}

		return refusal(fmt.Sprintf(
			"the IdP refused the devnet token exchange (%s): the caller is not authorized for devnet access, "+
				"or the caller's token cannot be exchanged (sign in again with an up-to-date panda)", code)), nil
	default:
		return devnetCred{}, fmt.Errorf("token exchange at %s returned HTTP %d", id.TokenURL, status)
	}

	if payload.AccessToken == "" || payload.ExpiresIn <= 0 {
		return devnetCred{}, fmt.Errorf("token exchange at %s returned no access token or expiry", id.TokenURL)
	}

	return devnetCred{
		token:   payload.AccessToken,
		expires: time.Now().Add(time.Duration(payload.ExpiresIn)*time.Second - devnetTokenSkew),
	}, nil
}

func (h *DevnetHandler) mint(ctx context.Context, exchanged, label string) (devnetCred, error) {
	provider := h.cfg.Identity.AuthenticatoorProvider
	if provider == "" {
		provider = DefaultDevnetAuthenticatoorProvider
	}

	authHost := fmt.Sprintf("auth.%s.%s", label, h.cfg.ResolvedSuffix())
	tokenURL := fmt.Sprintf("https://%s/%s/token", authHost, provider)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tokenURL, nil)
	if err != nil {
		return devnetCred{}, fmt.Errorf("creating token request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+exchanged)

	status, body, err := h.do(req)
	if err != nil {
		return devnetCred{}, fmt.Errorf("requesting token from %s: %w", tokenURL, err)
	}

	switch {
	case status == http.StatusOK:
	case status == http.StatusTooManyRequests:
		return devnetCred{}, fmt.Errorf("authenticatoor at %s is rate limited (HTTP 429)", tokenURL)
	case status == http.StatusNotFound:
		return refusal(fmt.Sprintf(
			"%s has no /%s/token endpoint: the devnet's authenticatoor predates bearer support, lacks the %q provider, "+
				"or that provider has no oidc.bearer block", authHost, provider, provider)), nil
	case status >= 300 && status < 400:
		return refusal(fmt.Sprintf("%s redirected /%s/token to a login page: edge protection covers the bearer endpoint",
			authHost, provider)), nil
	case status == http.StatusForbidden:
		return refusal(fmt.Sprintf("%s issued no token for the caller (HTTP 403): no access group in the devnet's grants "+
			"names them, or its %q provider's allowedGroups excludes them", authHost, provider)), nil
	case status >= 400 && status < 500:
		return refusal(fmt.Sprintf("%s rejected the devnet identity (HTTP %d): its %q provider does not trust this IdP application",
			authHost, status, provider)), nil
	default:
		return devnetCred{}, fmt.Errorf("authenticatoor at %s returned HTTP %d", tokenURL, status)
	}

	var payload struct {
		Token string `json:"token"`
		User  string `json:"user"`
		Expr  int64  `json:"expr"`
	}

	if err := json.Unmarshal(body, &payload); err != nil || !IsBearerToken(payload.Token) ||
		!time.Unix(payload.Expr, 0).After(time.Now().Add(devnetTokenSkew)) {
		return devnetCred{}, fmt.Errorf("invalid token response from %s", tokenURL)
	}

	return devnetCred{
		token:   payload.Token,
		user:    payload.User,
		expires: time.Unix(payload.Expr, 0).Add(-devnetTokenSkew),
	}, nil
}

func (h *DevnetHandler) do(req *http.Request) (int, []byte, error) {
	resp, err := h.authClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("reading response: %w", err)
	}

	return resp.StatusCode, body, nil
}

func (h *DevnetHandler) proxyFor(host string) *httputil.ReverseProxy {
	h.proxyMu.RLock()
	rp, ok := h.proxies[host]
	h.proxyMu.RUnlock()

	if ok {
		return rp
	}

	h.proxyMu.Lock()
	defer h.proxyMu.Unlock()

	if rp, ok = h.proxies[host]; ok {
		return rp
	}

	target := &url.URL{Scheme: "https", Host: host}

	rp = &httputil.ReverseProxy{Transport: h.transport}
	rp.Rewrite = func(pr *httputil.ProxyRequest) {
		pr.SetURL(target)
		pr.SetXForwarded()

		pr.Out.Header.Del("Authorization")
		pr.Out.Header.Del("Cookie")

		if req, _ := pr.In.Context().Value(devnetRequestKey{}).(devnetRequest); req.cred.token != "" {
			pr.Out.Header.Set("Authorization", "Bearer "+req.cred.token)
		}

		pr.Out.Host = host
	}

	rp.ModifyResponse = func(resp *http.Response) error {
		req, _ := resp.Request.Context().Value(devnetRequestKey{}).(devnetRequest)

		resp.Header.Set(DevnetIdentityHeader, req.identity())
		resp.Header.Del(DevnetIdentityReasonHeader)

		if req.cred.refused != "" {
			resp.Header.Set(DevnetIdentityReasonHeader, req.cred.refused)
		}

		if resp.StatusCode == http.StatusUnauthorized && req.mintKey != "" {
			h.minted.forget(req.mintKey)
		}

		return nil
	}

	rp.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
		h.log.WithError(err).WithField("upstream", host).Error("Proxy error")
		http.Error(w, fmt.Sprintf("proxy error: %v", err), http.StatusBadGateway)
	}

	h.proxies[host] = rp

	return rp
}

func (r devnetRequest) identity() string {
	if r.cred.token == "" {
		return devnetAnonymous
	}

	if r.cred.user == "" {
		return "unknown"
	}

	return r.cred.user
}

func refusal(reason string) devnetCred {
	return devnetCred{refused: reason, expires: time.Now().Add(devnetRefusalTTL)}
}

type callerTokenKey struct{}

func WithCallerToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, callerTokenKey{}, token)
}

func CallerTokenFromHeader(value string) string {
	scheme, token, ok := strings.Cut(value, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}

	return strings.TrimSpace(token)
}

func CallerTokenInContext(ctx context.Context) bool {
	token, _ := ctx.Value(callerTokenKey{}).(string)

	return token != ""
}

func callerToken(r *http.Request) string {
	token, _ := r.Context().Value(callerTokenKey{}).(string)

	return token
}

func tokenKey(token string) string {
	sum := sha256.Sum256([]byte(token))

	return hex.EncodeToString(sum[:])
}
