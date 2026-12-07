package hosted

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/sirupsen/logrus"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
	"golang.org/x/text/language"

	"github.com/ethpandaops/panda/pkg/proxy"
)

const (
	deviceCodeLifetime   = 30 * time.Minute
	devicePollInterval   = 5 * time.Second
	deviceWaitMax        = 60 * time.Second
	delegationLifetime   = time.Minute
	mcpPath              = "/mcp"
	accessClientID       = "panda-hosted"
	accessGrantID        = "access"
	wwwAuthenticateRealm = "panda"
	gcInterval           = 10 * time.Minute
	gcRetention          = 35 * 24 * time.Hour
)

const (
	callsPerMinute = 300
	callsBurst     = 120
	useRecordLimit = 5 * time.Second
)

var deviceCodePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)

type rateLimits struct {
	calls     *rateLimiter
	register  *ipRateLimiter
	authorize *ipRateLimiter
	device    *ipRateLimiter
	wait      *ipRateLimiter
	token     *ipRateLimiter
}

func newRateLimits(ip clientIP) rateLimits {
	return rateLimits{
		calls:     newRateLimiter(callsPerMinute, callsBurst),
		register:  newIPRateLimiter(10, 10, ip),
		authorize: newIPRateLimiter(60, 30, ip),
		device:    newIPRateLimiter(10, 10, ip),
		wait:      newIPRateLimiter(30, 10, ip),
		token:     newIPRateLimiter(120, 60, ip),
	}
}

// Options are the inputs New needs besides the hosted config.
type Options struct {
	Log logrus.FieldLogger
	// ProxyURL is the proxy the person's access summary is read from.
	ProxyURL string
	// ProxyAudience is the audience that proxy expects in delegation
	// assertions.
	ProxyAudience string
	// Web holds the built web app, with index.html at its root.
	Web fs.FS
}

// Service is hosted panda: OAuth for agents, sign-in and the web app for
// people, and per-request delegated credentials for agent calls.
type Service struct {
	cfg      Config
	log      logrus.FieldLogger
	store    *store
	storage  *opStorage
	provider *op.Provider
	upstream *upstream
	sealer   *sealer
	key      *signingKey
	proxyURL string
	proxyAud string
	web      fs.FS
	http     *http.Client
	waits    *deviceWaits
	limits   rateLimits
	stop     context.CancelFunc
	stopped  sync.WaitGroup
}

// New connects to the database, applies its schema and builds the OAuth
// provider.
func New(ctx context.Context, cfg Config, opts Options) (*Service, error) {
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	encKey, _ := base64.StdEncoding.DecodeString(cfg.EncryptionKey)

	seal, err := newSealer(encKey)
	if err != nil {
		return nil, err
	}

	key, err := loadSigningKey(cfg.SigningKeyFile)
	if err != nil {
		return nil, err
	}

	st, err := openStore(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}

	clients := newClientResolver(st)
	if err := clients.ensureDeviceClient(ctx); err != nil {
		st.close()

		return nil, err
	}

	up, err := newUpstream(ctx, cfg, st, seal)
	if err != nil {
		st.close()

		return nil, err
	}

	var cryptoKey [32]byte
	copy(cryptoKey[:], encKey)

	crypto := op.NewAES256GCMCrypto(cryptoKey, "")

	storage := &opStorage{
		store:      st,
		key:        key,
		clients:    clients,
		crypto:     crypto,
		idleExpiry: cfg.IdleExpiry,
		tokenTTL:   cfg.AccessTokenTTL,
	}

	providerOpts := []op.Option{op.WithCrypto(crypto)}
	if strings.HasPrefix(cfg.BaseURL, "http://") {
		providerOpts = append(providerOpts, op.WithAllowInsecure())
	}

	provider, err := op.NewProvider(&op.Config{
		CryptoKey:             cryptoKey,
		CodeMethodS256:        true,
		AuthMethodPost:        true,
		GrantTypeRefreshToken: true,
		SupportedUILocales:    []language.Tag{language.English},
		DeviceAuthorization: op.DeviceAuthorizationConfig{
			Lifetime:     deviceCodeLifetime,
			PollInterval: devicePollInterval,
			UserFormPath: "/device",
			UserCode:     op.UserCodeBase20,
		},
	}, storage, op.StaticIssuer(cfg.BaseURL), providerOpts...)
	if err != nil {
		st.close()

		return nil, err
	}

	web := opts.Web
	if web != nil {
		if _, err := fs.Stat(web, "index.html"); err != nil {
			web = nil
		}
	}

	runCtx, stop := context.WithCancel(context.WithoutCancel(ctx))

	s := &Service{
		cfg:      cfg,
		log:      opts.Log.WithField("component", "hosted"),
		store:    st,
		storage:  storage,
		provider: provider,
		upstream: up,
		sealer:   seal,
		key:      key,
		proxyURL: strings.TrimRight(opts.ProxyURL, "/"),
		proxyAud: opts.ProxyAudience,
		web:      web,
		http:     &http.Client{Timeout: 30 * time.Second},
		waits:    newDeviceWaits(runCtx, st.deviceDecided),
		limits:   newRateLimits(newClientIP(cfg.ClientIP)),
		stop:     stop,
	}

	s.stopped.Add(1)

	go s.collectGarbage(runCtx)

	return s, nil
}

// Close stops background work and releases the database pool.
func (s *Service) Close() {
	s.stop()
	s.stopped.Wait()
	s.store.close()
}

func (s *Service) collectGarbage(ctx context.Context) {
	defer s.stopped.Done()

	ticker := time.NewTicker(gcInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if err := s.store.gc(ctx, s.cfg.IdleExpiry, gcRetention); err != nil && ctx.Err() == nil {
			s.log.WithError(err).Warn("Hosted garbage collection failed")
		}
	}
}

// BaseURL is the public URL people and agents reach hosted panda on.
func (s *Service) BaseURL() string {
	return s.cfg.BaseURL
}

// MCPURL is the URL agents add as an MCP server.
func (s *Service) MCPURL() string {
	return s.cfg.BaseURL + mcpPath
}

// Routes mounts the OAuth endpoints, sign-in, the web API and the web app.
func (s *Service) Routes(r chi.Router) {
	r.With(s.limits.authorize.middleware, s.addIssuerToRedirects, s.authorizeParams).Handle("/authorize", s.provider)
	r.With(s.addIssuerToRedirects).Handle("/authorize/callback", http.HandlerFunc(s.handleAuthorizeCallback))
	r.With(s.limits.token.middleware, s.tokenScratch, ignoreUnknownRefreshScopes).Handle("/oauth/token", s.provider)
	r.With(s.limits.token.middleware).Handle("/revoke", s.provider)
	r.With(s.limits.device.middleware, s.captureDeviceAgentName).Handle("/device_authorization", s.provider)

	for _, path := range []string{"/userinfo", "/end_session", "/keys"} {
		r.Handle(path, s.provider)
	}

	r.Get("/.well-known/oauth-protected-resource", s.handleResourceMetadata)
	r.Get("/.well-known/oauth-protected-resource"+mcpPath, s.handleResourceMetadata)
	r.Get("/.well-known/oauth-authorization-server", s.handleServerMetadata)
	r.Get("/.well-known/openid-configuration", s.handleServerMetadata)
	r.With(s.limits.register.middleware).Post("/oauth/register", s.handleRegister)
	r.With(s.limits.wait.middleware).Post("/oauth/device/wait", s.handleDeviceWait)
	r.Get("/connect.md", s.handleConnectDoc)

	r.With(frameDenied).Get("/auth/login", s.handleLogin)
	r.With(frameDenied).Get("/auth/callback", s.handleLoginCallback)
	r.With(frameDenied).Post("/auth/logout", s.handleLogout)

	r.Route("/api/hosted/v1", s.webAPI)

	s.mountWebApp(r)
}

func (s *Service) handleResourceMetadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 s.MCPURL(),
		"resource_name":            "panda",
		"authorization_servers":    []string{s.cfg.BaseURL},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         []string{pandaScope, oidc.ScopeOfflineAccess},
	})
}

func (s *Service) handleServerMetadata(w http.ResponseWriter, r *http.Request) {
	ctx := op.ContextWithIssuer(r.Context(), s.cfg.BaseURL)

	cfg := op.CreateDiscoveryConfig(ctx, s.provider, s.storage)
	cfg.RegistrationEndpoint = s.cfg.BaseURL + "/oauth/register"
	cfg.ClientIDMetadataDocumentSupported = true
	cfg.CodeChallengeMethodsSupported = []oidc.CodeChallengeMethod{oidc.CodeChallengeMethodS256}
	cfg.ScopesSupported = []string{pandaScope, oidc.ScopeOfflineAccess}
	cfg.ResponseTypesSupported = []string{string(oidc.ResponseTypeCode)}
	cfg.GrantTypesSupported = []oidc.GrantType{oidc.GrantTypeCode, oidc.GrantTypeRefreshToken, oidc.GrantTypeDeviceCode}
	cfg.ResponseModesSupported = []string{string(oidc.ResponseModeQuery)}
	cfg.IntrospectionEndpoint = ""
	cfg.IntrospectionEndpointAuthMethodsSupported = nil
	cfg.IntrospectionEndpointAuthSigningAlgValuesSupported = nil

	data, _ := json.Marshal(cfg)

	var doc map[string]any
	_ = json.Unmarshal(data, &doc)
	doc["authorization_response_iss_parameter_supported"] = true

	writeJSON(w, http.StatusOK, doc)
}

func (s *Service) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registrationRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxClientMetadataSize)).Decode(&req); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "request body must be JSON client metadata")
		return
	}

	resp, err := s.storage.clients.register(r.Context(), req)
	if err != nil {
		s.log.WithError(err).Debug("Client registration refused")
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", err.Error())

		return
	}

	writeJSON(w, http.StatusCreated, resp)
}

func (s *Service) handleDeviceWait(w http.ResponseWriter, r *http.Request) {
	deviceCode := r.PostFormValue("device_code")
	if !deviceCodePattern.MatchString(deviceCode) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"status": "invalid"})
		return
	}

	d, err := s.store.deviceByDeviceHash(r.Context(), deviceCodeHash(deviceCode))

	switch {
	case errors.Is(err, errNotFound) || (err == nil && !time.Now().Before(d.ExpiresAt)):
		writeJSON(w, http.StatusNotFound, map[string]string{"status": "unknown"})
		return
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
		return
	case d.Decided:
		writeJSON(w, http.StatusOK, map[string]string{"status": "decided"})
		return
	}

	waiter, err := s.waits.join(d.WaitID)
	if err != nil {
		w.Header().Set("Retry-After", "5")
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"status": "busy"})

		return
	}
	defer s.waits.leave(d.WaitID, waiter)

	timer := time.NewTimer(min(deviceWaitMax, time.Until(d.ExpiresAt)))
	defer timer.Stop()

	select {
	case <-waiter.done:
		writeJSON(w, http.StatusOK, map[string]string{"status": "decided"})
	case <-timer.C:
		writeJSON(w, http.StatusOK, map[string]string{"status": "pending"})
	case <-r.Context().Done():
	}
}

func (s *Service) handleAuthorizeCallback(w http.ResponseWriter, r *http.Request) {
	req, err := s.store.getAuthRequest(r.Context(), r.FormValue("id"))
	if errors.Is(err, errNotFound) {
		http.Error(w, "this request has expired or was already answered", http.StatusBadRequest)
		return
	}

	if err != nil {
		s.serverError(w, err)
		return
	}

	client, err := s.store.getClient(r.Context(), req.ClientID)
	if err != nil && !errors.Is(err, errNotFound) {
		s.serverError(w, err)
		return
	}

	if err != nil || !redirectAllowed(client.RedirectURIs, req.RedirectURI) {
		http.Error(w, "the agent's redirect URI is not allowed", http.StatusBadRequest)
		return
	}

	if req.Status != authDenied {
		s.provider.ServeHTTP(w, r)
		return
	}

	if _, err := s.store.takeDeniedAuthRequest(r.Context(), req.ID); err != nil {
		http.Error(w, "this request has expired or was already answered", http.StatusBadRequest)
		return
	}

	redirect, _ := url.Parse(req.RedirectURI)
	q := redirect.Query()
	q.Set("error", "access_denied")
	q.Set("error_description", "the person declined")
	q.Set("iss", s.cfg.BaseURL)

	if req.State != "" {
		q.Set("state", req.State)
	}

	redirect.RawQuery = q.Encode()
	http.Redirect(w, r, redirect.String(), http.StatusFound)
}

// addIssuerToRedirects adds RFC 9207's iss parameter to authorization
// responses, which the OAuth library does not do itself.
func (s *Service) addIssuerToRedirects(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&issuerWriter{ResponseWriter: w, issuer: s.cfg.BaseURL}, r)
	})
}

type issuerWriter struct {
	http.ResponseWriter
	issuer string
}

func (i *issuerWriter) WriteHeader(code int) {
	if code == http.StatusFound || code == http.StatusSeeOther {
		if loc := i.Header().Get("Location"); loc != "" {
			if u, err := url.Parse(loc); err == nil && u.IsAbs() {
				q := u.Query()
				if (q.Has("code") || q.Has("error")) && !q.Has("iss") {
					q.Set("iss", i.issuer)
					u.RawQuery = q.Encode()
					i.Header().Set("Location", u.String())
				}
			}
		}
	}

	i.ResponseWriter.WriteHeader(code)
}

func (s *Service) authorizeParams(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "cannot parse the authorization request", http.StatusBadRequest)
			return
		}

		if mode := r.Form.Get("response_mode"); mode != "" && mode != string(oidc.ResponseModeQuery) {
			http.Error(w, "only response_mode query is supported", http.StatusBadRequest)
			return
		}

		if rt := r.Form.Get("response_type"); rt != string(oidc.ResponseTypeCode) {
			http.Error(w, "only response_type code is supported", http.StatusBadRequest)
			return
		}

		if strings.TrimSpace(r.Form.Get("scope")) == "" {
			r.Form.Set("scope", pandaScope)
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Service) tokenScratch(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(withTokenScratch(r.Context())))
	})
}

// ignoreUnknownRefreshScopes drops scopes a refresh request cannot narrow to,
// which zitadel/oidc would otherwise refuse with invalid_scope.
func ignoreUnknownRefreshScopes(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.ParseForm() == nil && r.PostForm.Get("grant_type") == string(oidc.GrantTypeRefreshToken) && r.PostForm.Has("scope") {
			kept := slices.DeleteFunc(strings.Fields(r.PostForm.Get("scope")), func(scope string) bool {
				return !slices.Contains(refreshScopes, scope)
			})

			for _, form := range []url.Values{r.PostForm, r.Form} {
				if len(kept) == 0 {
					form.Del("scope")
				} else {
					form.Set("scope", strings.Join(kept, " "))
				}
			}
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Service) captureDeviceAgentName(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}

		_ = r.ParseForm()
		name := agentName(r.PostForm.Get("agent_name"))

		buf := &bufferedWriter{ResponseWriter: w}
		next.ServeHTTP(buf, r)

		var resp struct {
			DeviceCode string `json:"device_code"`
		}

		if name != "" && json.Unmarshal(buf.body.Bytes(), &resp) == nil && resp.DeviceCode != "" {
			_ = s.store.setDeviceAgentName(context.WithoutCancel(r.Context()), deviceCodeHash(resp.DeviceCode), name)
		}
	})
}

type bufferedWriter struct {
	http.ResponseWriter
	body bytes.Buffer
}

func (b *bufferedWriter) Write(p []byte) (int, error) {
	b.body.Write(p)

	return b.ResponseWriter.Write(p)
}

// Caller is the agent connection a request is made through.
type Caller struct {
	Principal string
	Username  string
	GrantID   string
	ClientID  string
	AgentName string
	Product   string
	// Permissions are what the person granted the connection when the
	// request was authenticated.
	Permissions Permissions
}

type callerKey struct{}

type callerContext struct {
	caller  *Caller
	service *Service
}

// CallerFrom returns the agent connection of an authenticated agent request.
func CallerFrom(ctx context.Context) (*Caller, bool) {
	c, ok := ctx.Value(callerKey{}).(*callerContext)
	if !ok {
		return nil, false
	}

	return c.caller, true
}

// CarryCaller copies the agent connection from src onto dst, for libraries
// that build a fresh context per request.
func CarryCaller(dst, src context.Context) context.Context {
	if c, ok := src.Value(callerKey{}).(*callerContext); ok {
		return context.WithValue(dst, callerKey{}, c)
	}

	return dst
}

// ProxyHeaders returns the headers that authenticate a proxy request as the
// person, delegated to the agent: their current upstream token and a short
// assertion, for the proxy that expects audience, that binds the connection
// and its current permissions to that token. It fails once the connection is
// revoked or expired.
func ProxyHeaders(ctx context.Context, audience string) (http.Header, error) {
	c, ok := ctx.Value(callerKey{}).(*callerContext)
	if !ok {
		return nil, errors.New("no agent connection on this request")
	}

	grant, err := c.service.store.getGrant(ctx, c.caller.GrantID)
	if err != nil && !errors.Is(err, errNotFound) {
		return nil, err
	}

	if err != nil || grant.Principal != c.caller.Principal || !grant.active(time.Now(), c.service.cfg.IdleExpiry) {
		return nil, errGrantInactive
	}

	return c.service.proxyHeaders(ctx, audience, grant.Principal, grant.ClientID, grant.ID, grant.Permissions)
}

// WithConnection returns ctx acting through the person's connection grantID,
// for requests the person makes themselves on a connection's behalf, such as
// publishing an upload the agent prepared.
func (s *Service) WithConnection(ctx context.Context, principal, grantID string) (context.Context, error) {
	grant, err := s.store.getGrant(ctx, grantID)
	if err != nil && !errors.Is(err, errNotFound) {
		return ctx, err
	}

	if err != nil || grant.Principal != principal || !grant.active(time.Now(), s.cfg.IdleExpiry) {
		return ctx, errGrantInactive
	}

	return context.WithValue(ctx, callerKey{}, &callerContext{caller: callerFromGrant(grant, ""), service: s}), nil
}

func callerFromGrant(g grantRecord, username string) *Caller {
	return &Caller{
		Principal:   g.Principal,
		Username:    username,
		GrantID:     g.ID,
		ClientID:    g.ClientID,
		AgentName:   g.AgentName,
		Product:     g.Product,
		Permissions: g.Permissions,
	}
}

// RecordUse counts one call of operation on the request's connection and
// adds it to the audit log.
func RecordUse(ctx context.Context, operation string, failed, denied bool) {
	c, ok := ctx.Value(callerKey{}).(*callerContext)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), useRecordLimit)
	defer cancel()

	if err := c.service.store.recordUse(ctx, c.caller.GrantID, operation, failed, denied); err != nil {
		c.service.log.WithError(err).Warn("Failed to record connection use")
	}
}

func (s *Service) proxyHeaders(ctx context.Context, audience, principal, clientID, grantID string, perms Permissions) (http.Header, error) {
	if audience == "" {
		return nil, errors.New("no delegation audience for this proxy")
	}

	tok, err := s.upstream.token(ctx, principal)
	if err != nil {
		return nil, err
	}

	now := time.Now()

	claims := proxy.DelegationClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.cfg.BaseURL,
			Subject:   tok.subject,
			Audience:  jwt.ClaimStrings{audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(delegationLifetime)),
			ID:        randomToken(12),
		},
		TokenHash:   proxy.TokenHash(tok.raw),
		ClientID:    clientID,
		GrantID:     grantID,
		Permissions: perms.delegated(),
	}

	token := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	token.Header["kid"] = s.key.id

	assertion, err := token.SignedString(s.key.key)
	if err != nil {
		return nil, err
	}

	h := http.Header{}
	h.Set("Authorization", "Bearer "+tok.raw)
	h.Set(proxy.DelegationHeader, assertion)

	return h, nil
}

// AgentMiddleware authenticates agent requests by their access token and
// puts the connection on the request context. Requests without a valid
// token get a 401 that points at the protected-resource metadata.
func (s *Service) AgentMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, err := s.authenticateAgent(r)
		if errors.Is(err, errIdentityUnavailable) {
			s.log.WithError(err).Warn("Could not revalidate an agent's person")
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable", "message": unavailableMessage(err)})

			return
		}

		if err != nil {
			s.unauthorized(w, err)
			return
		}

		if ok, retry := s.limits.calls.allow(caller.Principal); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate_limited", "message": "too many calls; slow down and retry after the Retry-After delay"})

			return
		}

		ctx := context.WithValue(r.Context(), callerKey{}, &callerContext{caller: caller, service: s})

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

var (
	errNoToken             = errors.New("missing bearer token")
	errIdentityUnavailable = errors.New("the identity provider could not be reached; try again shortly")
)

func (s *Service) authenticateAgent(r *http.Request) (*Caller, error) {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		return nil, errNoToken
	}

	plain, err := s.provider.Crypto().Decrypt(strings.TrimSpace(strings.TrimPrefix(header, "Bearer ")))
	if err != nil {
		return nil, errors.New("invalid token")
	}

	tokenID, grantID, ok := strings.Cut(plain, ":")
	if !ok {
		return nil, errors.New("invalid token")
	}

	access, err := s.store.accessToken(r.Context(), tokenID)
	if err != nil || access.GrantID != grantID {
		return nil, errors.New("invalid or expired token")
	}

	grant, err := s.store.getGrant(r.Context(), access.GrantID)
	if err != nil || !grant.active(time.Now(), s.cfg.IdleExpiry) {
		return nil, errors.New("the connection was revoked or expired")
	}

	principal := grant.Principal

	if err := s.revalidate(r.Context(), principal); err != nil {
		return nil, err
	}

	u, err := s.store.getUser(r.Context(), principal)
	if err != nil {
		return nil, errors.New("unknown person")
	}

	return callerFromGrant(grant, u.Username), nil
}

func unavailableMessage(err error) string {
	if errors.Is(err, errUpstreamNoBearer) {
		return errUpstreamNoBearer.Error()
	}

	return errIdentityUnavailable.Error()
}

func (s *Service) revalidate(ctx context.Context, principal string) error {
	if _, err := s.upstream.token(ctx, principal); err != nil {
		if errors.Is(err, errUpstreamSessionEnded) {
			return errUpstreamSessionEnded
		}

		return fmt.Errorf("%w: %w", errIdentityUnavailable, err)
	}

	return nil
}

func (s *Service) unauthorized(w http.ResponseWriter, err error) {
	challenge := fmt.Sprintf(`Bearer realm="%s", resource_metadata="%s/.well-known/oauth-protected-resource%s"`,
		wwwAuthenticateRealm, s.cfg.BaseURL, mcpPath)
	if !errors.Is(err, errNoToken) {
		challenge += fmt.Sprintf(`, error="invalid_token", error_description=%q`, err.Error())
	}

	w.Header().Set("WWW-Authenticate", challenge)
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized", "message": err.Error()})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOAuthError(w http.ResponseWriter, status int, code, description string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": description})
}

func sessionHash(id string) []byte {
	sum := sha256.Sum256([]byte("session:" + id))

	return sum[:]
}
