package hosted

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"github.com/ethpandaops/panda/pkg/proxy"
)

const (
	sessionCookie   = "panda_session"
	loginCookie     = "panda_login"
	sessionLifetime = 12 * time.Hour
	csrfHeader      = "X-Panda-CSRF"
)

type agentInfo struct {
	ClientID string `json:"client_id"`
	Name     string `json:"name"`
	Product  string `json:"product"`
	Kind     string `json:"kind"`
	Host     string `json:"host,omitempty"`
	Verified bool   `json:"verified"`
}

func agentFromClient(c clientRecord, name string) agentInfo {
	a := agentInfo{ClientID: c.ID, Name: firstNonEmpty(name, c.Name), Kind: c.Kind}
	if c.Kind == clientKindMetadata {
		a.Host = c.Host
		a.Verified = true
	}

	a.Product = a.Name

	return a
}

type webUser struct {
	user
	Admin bool
}

type webUserKey struct{}

func setFrameHeaders(h http.Header) {
	h.Set("Content-Security-Policy", "frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
}

func frameDenied(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setFrameHeaders(w.Header())
		next.ServeHTTP(w, r)
	})
}

func (s *Service) webAPI(r chi.Router) {
	r.Use(frameDenied)
	r.Get("/info", s.handleInfo)

	r.Group(func(r chi.Router) {
		r.Use(s.requireSession)
		r.Get("/session", s.handleSession)
		r.Get("/access", s.handleAccess)
		r.Get("/connections", s.handleListConnections)
		r.Patch("/connections/{id}", s.handleUpdateConnection)
		r.Delete("/connections/{id}", s.handleRevokeConnection)
		r.Delete("/connections", s.handleRevokeAll)
		r.Get("/consent/{id}", s.handleGetConsent)
		r.Post("/consent/{id}", s.handleDecideConsent)
		r.Get("/device/{code}", s.handleGetDevice)
		r.Post("/device/{code}", s.handleDecideDevice)
		r.Get("/admin/usage", s.handleAdminUsage)
	})
}

func (s *Service) handleInfo(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"mcp_url":        s.MCPURL(),
		"connect_md_url": s.cfg.BaseURL + "/connect.md",
		"base_url":       s.cfg.BaseURL,
	})
}

func (s *Service) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Header.Get(csrfHeader) == "" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "csrf", "message": "missing " + csrfHeader + " header"})
			return
		}

		cookie, err := r.Cookie(sessionCookie)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated", "message": "sign in first"})
			return
		}

		principal, err := s.store.sessionPrincipal(r.Context(), sessionHash(cookie.Value))
		if errors.Is(err, errNotFound) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated", "message": "sign in first"})
			return
		}

		if err != nil {
			s.serverError(w, err)
			return
		}

		if err := s.revalidate(r.Context(), principal); err != nil {
			if errors.Is(err, errIdentityUnavailable) {
				s.log.WithError(err).Warn("Could not revalidate a signed-in person")
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable", "message": unavailableMessage(err)})

				return
			}

			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated", "message": "sign in again"})

			return
		}

		u, err := s.store.getUser(r.Context(), principal)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated", "message": "sign in again"})
			return
		}

		ctx := context.WithValue(r.Context(), webUserKey{}, &webUser{user: u, Admin: s.isAdmin(u)})

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// PersonMiddleware authenticates a signed-in person's browser session for
// pages served outside the web app. Signed-out GET requests are sent to sign
// in and come back afterwards; other methods need the X-Panda-CSRF header.
func (s *Service) PersonMiddleware(next http.Handler) http.Handler {
	session := s.requireSession(next)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && !s.hasSession(r) {
			http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape(safeReturnTo(r.URL.RequestURI())), http.StatusFound)
			return
		}

		session.ServeHTTP(w, r)
	})
}

func (s *Service) hasSession(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}

	_, err = s.store.sessionPrincipal(r.Context(), sessionHash(cookie.Value))

	return !errors.Is(err, errNotFound)
}

// PersonFrom returns the principal of a request authenticated by
// PersonMiddleware.
func PersonFrom(ctx context.Context) (string, bool) {
	u, ok := ctx.Value(webUserKey{}).(*webUser)
	if !ok || u == nil {
		return "", false
	}

	return u.Principal, true
}

func (s *Service) isAdmin(u user) bool {
	if slices.Contains(s.cfg.Admins.Principals, u.Principal) {
		return true
	}

	for _, g := range u.Groups {
		if slices.Contains(s.cfg.Admins.Groups, g) {
			return true
		}
	}

	return false
}

func currentUser(r *http.Request) *webUser {
	u, _ := r.Context().Value(webUserKey{}).(*webUser)

	return u
}

func (s *Service) handleSession(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)

	writeJSON(w, http.StatusOK, map[string]any{
		"principal":  u.Principal,
		"username":   u.Username,
		"name":       u.Name,
		"avatar_url": u.AvatarURL,
		"is_admin":   u.Admin,
	})
}

type connectionView struct {
	ID          string      `json:"id"`
	Agent       agentInfo   `json:"agent"`
	Permissions Permissions `json:"permissions"`
	CreatedAt   time.Time   `json:"created_at"`
	LastUsedAt  *time.Time  `json:"last_used_at"`
	ExpiresAt   time.Time   `json:"expires_at"`
	Calls7d     int64       `json:"calls_7d"`
}

func (s *Service) connectionView(g grantRecord) connectionView {
	agent := agentFromClient(g.Client, g.AgentName)
	agent.Product = g.Product

	return connectionView{
		ID:          g.ID,
		Agent:       agent,
		Permissions: g.Permissions.normalized(),
		CreatedAt:   g.CreatedAt,
		LastUsedAt:  g.LastUsedAt,
		ExpiresAt:   g.lastActivity().Add(s.cfg.IdleExpiry),
		Calls7d:     g.Calls7d,
	}
}

func (s *Service) handleListConnections(w http.ResponseWriter, r *http.Request) {
	grants, err := s.store.listGrants(r.Context(), currentUser(r).Principal)
	if err != nil {
		s.serverError(w, err)
		return
	}

	views := []connectionView{}

	for _, g := range grants {
		if g.active(time.Now(), s.cfg.IdleExpiry) {
			views = append(views, s.connectionView(g))
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{"connections": views})
}

func (s *Service) handleAccess(w http.ResponseWriter, r *http.Request) {
	access, ok := s.personAccess(w, r)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, access)
}

func (s *Service) personAccess(w http.ResponseWriter, r *http.Request) (proxy.AccessResponse, bool) {
	access, err := s.accessFor(r.Context(), currentUser(r).Principal)
	if err != nil {
		s.log.WithError(err).Warn("Reading a person's access from the proxy failed")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable", "message": "Could not read what you can access. Try again shortly."})

		return access, false
	}

	return access, true
}

func (s *Service) grantedPermissions(w http.ResponseWriter, r *http.Request, requested Permissions) (Permissions, bool) {
	access, ok := s.personAccess(w, r)
	if !ok {
		return Permissions{}, false
	}

	granted := grantable(access, requested)
	if granted.empty() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "Choose at least one permission you have. To remove every permission, revoke the agent."})

		return Permissions{}, false
	}

	return granted, true
}

func (s *Service) handleUpdateConnection(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Permissions Permissions `json:"permissions"`
	}

	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid body"})
		return
	}

	u := currentUser(r)
	id := chi.URLParam(r, "id")

	perms, ok := s.grantedPermissions(w, r, body.Permissions)
	if !ok {
		return
	}

	if err := s.store.updateGrantPermissions(r.Context(), u.Principal, id, perms); err != nil {
		s.notFoundOr(w, err)
		return
	}

	grant, err := s.store.getGrant(r.Context(), id)
	if err != nil {
		s.serverError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, s.connectionView(grant))
}

func (s *Service) handleRevokeConnection(w http.ResponseWriter, r *http.Request) {
	if err := s.store.revokeGrant(r.Context(), currentUser(r).Principal, chi.URLParam(r, "id"), "revoked_by_user"); err != nil {
		s.notFoundOr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleRevokeAll(w http.ResponseWriter, r *http.Request) {
	if err := s.store.revokeAllGrants(r.Context(), currentUser(r).Principal, "revoked_by_user"); err != nil {
		s.serverError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

type consentView struct {
	ID        string               `json:"id"`
	Flow      string               `json:"flow"`
	UserCode  string               `json:"user_code,omitempty"`
	Agent     agentInfo            `json:"agent"`
	ExpiresAt time.Time            `json:"expires_at"`
	Access    proxy.AccessResponse `json:"access"`
	Defaults  Permissions          `json:"defaults"`
}

func (s *Service) handleGetConsent(w http.ResponseWriter, r *http.Request) {
	req, err := s.store.getAuthRequest(r.Context(), chi.URLParam(r, "id"))
	if err != nil || req.Status != authPending {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": "this request has expired or was already answered"})
		return
	}

	client, err := s.store.getClient(r.Context(), req.ClientID)
	if err != nil {
		s.serverError(w, err)
		return
	}

	access, ok := s.personAccess(w, r)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, consentView{
		ID: req.ID, Flow: "authorization_code", Agent: agentFromClient(client, ""),
		ExpiresAt: req.ExpiresAt, Access: access, Defaults: defaultPermissions(access),
	})
}

type decision struct {
	Decision    string      `json:"decision"`
	Permissions Permissions `json:"permissions"`
}

func (s *Service) readDecision(w http.ResponseWriter, r *http.Request) (bool, Permissions, bool) {
	var d decision
	if err := json.NewDecoder(r.Body).Decode(&d); err != nil || (d.Decision != "allow" && d.Decision != "deny") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "decision must be allow or deny"})
		return false, Permissions{}, false
	}

	if d.Decision == "deny" {
		return false, Permissions{}, true
	}

	perms, ok := s.grantedPermissions(w, r, d.Permissions)

	return ok, perms, ok
}

func (s *Service) handleDecideConsent(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)

	req, err := s.store.getAuthRequest(r.Context(), chi.URLParam(r, "id"))
	if err != nil || req.Status != authPending {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": "this request has expired or was already answered"})
		return
	}

	client, err := s.store.getClient(r.Context(), req.ClientID)
	if err != nil {
		s.serverError(w, err)
		return
	}

	if !redirectAllowed(client.RedirectURIs, req.RedirectURI) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "the agent's redirect URI is not allowed"})
		return
	}

	allow, perms, ok := s.readDecision(w, r)
	if !ok {
		return
	}

	if allow {
		agent := agentFromClient(client, "")
		grant := grantRecord{
			ID: "grt_" + randomToken(12), Principal: u.Principal, ClientID: client.ID,
			AgentName: agent.Name, Product: agent.Product, Permissions: perms,
		}

		req.AuthTime = time.Now()
		err = s.store.approveAuthRequest(r.Context(), req, grant)
	} else {
		err = s.store.denyAuthRequest(r.Context(), req.ID)
	}

	if err != nil {
		if errors.Is(err, errNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": "this request has expired or was already answered"})
			return
		}

		s.serverError(w, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"redirect_url": s.basePath() + "/authorize/callback?id=" + url.QueryEscape(req.ID)})
}

func (s *Service) basePath() string {
	u, err := url.Parse(s.cfg.BaseURL)
	if err != nil {
		return ""
	}

	return strings.TrimRight(u.Path, "/")
}

func normalizeUserCode(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	code = strings.ReplaceAll(code, " ", "")

	if len(code) == 8 && !strings.Contains(code, "-") {
		code = code[:4] + "-" + code[4:]
	}

	return code
}

func (s *Service) pendingDevice(ctx context.Context, code string) (deviceRecord, clientRecord, error) {
	d, err := s.store.deviceByUserCodeHash(ctx, userCodeHash(code))
	if err != nil || d.Decided || !time.Now().Before(d.ExpiresAt) {
		return d, clientRecord{}, errNotFound
	}

	c, err := s.store.getClient(ctx, d.ClientID)
	if err == nil && c.Kind != clientKindDevice {
		return d, c, errNotFound
	}

	return d, c, err
}

func (s *Service) handleGetDevice(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "code")

	d, client, err := s.pendingDevice(r.Context(), code)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": "this code is wrong, expired, or was already used"})
		return
	}

	access, ok := s.personAccess(w, r)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, consentView{
		ID: normalizeUserCode(code), Flow: "device", UserCode: normalizeUserCode(code), Agent: deviceAgent(client, d),
		ExpiresAt: d.ExpiresAt, Access: access, Defaults: defaultPermissions(access),
	})
}

func deviceAgent(c clientRecord, d deviceRecord) agentInfo {
	a := agentFromClient(c, d.AgentName)
	a.Host = ""
	a.Verified = false

	if d.AgentName == "" {
		a.Name = "Unnamed agent"
		a.Product = a.Name
	}

	return a
}

func (s *Service) handleDecideDevice(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)

	d, client, err := s.pendingDevice(r.Context(), chi.URLParam(r, "code"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": "this code is wrong, expired, or was already used"})
		return
	}

	allow, perms, ok := s.readDecision(w, r)
	if !ok {
		return
	}

	var grant *grantRecord

	if allow {
		agent := deviceAgent(client, d)
		grant = &grantRecord{
			ID: "grt_" + randomToken(12), Principal: u.Principal, ClientID: client.ID,
			AgentName: agent.Name, Product: agent.Product, Permissions: perms,
		}
	}

	if err := s.store.decideDevice(r.Context(), d.UserCodeHash, u.Principal, grant); err != nil {
		s.notFoundOr(w, err)
		return
	}

	s.waits.notify(d.WaitID)

	writeJSON(w, http.StatusOK, map[string]bool{"agent_waiting": s.waits.waiting(d.WaitID)})
}

func (s *Service) handleAdminUsage(w http.ResponseWriter, r *http.Request) {
	if !currentUser(r).Admin {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "admins only"})
		return
	}

	totals, err := s.store.usageTotals(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}

	products, err := s.store.usageByProduct(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}

	daily, err := s.store.dailyUsage(r.Context(), 30)
	if err != nil {
		s.serverError(w, err)
		return
	}

	if products == nil {
		products = []productUsage{}
	}

	if daily == nil {
		daily = []dailyUsage{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"generated_at": time.Now().UTC(),
		"totals":       totals,
		"products":     products,
		"daily":        daily,
	})
}

func (s *Service) serverError(w http.ResponseWriter, err error) {
	s.log.WithError(err).Error("Hosted request failed")
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": "something went wrong"})
}

func (s *Service) notFoundOr(w http.ResponseWriter, err error) {
	if errors.Is(err, errNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": "not found"})
		return
	}

	s.serverError(w, err)
}

type loginState struct {
	State    string `json:"s"`
	Verifier string `json:"v"`
	Nonce    string `json:"n"`
	ReturnTo string `json:"r"`
}

func safeReturnTo(raw string) string {
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || hasUnsafePathRune(raw) {
		return "/"
	}

	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" ||
		!strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") || hasUnsafePathRune(u.Path) {
		return "/"
	}

	out := u.String()
	if !strings.HasPrefix(out, "/") || strings.HasPrefix(out, "//") {
		return "/"
	}

	return out
}

func hasUnsafePathRune(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return r == '\\' || unicode.IsControl(r) || unicode.IsSpace(r)
	})
}

func (s *Service) secureCookies() bool {
	return strings.HasPrefix(s.cfg.BaseURL, "https://")
}

func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request) {
	st := loginState{
		State:    randomToken(16),
		Verifier: randomToken(32),
		Nonce:    randomToken(16),
		ReturnTo: safeReturnTo(r.URL.Query().Get("return_to")),
	}

	data, _ := json.Marshal(st)

	http.SetCookie(w, &http.Cookie{
		Name: loginCookie, Value: base64.RawURLEncoding.EncodeToString(s.sealer.seal(data)),
		Path: "/auth", MaxAge: 600, HttpOnly: true, Secure: s.secureCookies(), SameSite: http.SameSiteLaxMode,
	})

	http.Redirect(w, r, s.upstream.authCodeURL(st.State, st.Verifier, st.Nonce), http.StatusFound)
}

func (s *Service) handleLoginCallback(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(loginCookie)
	if err != nil {
		http.Redirect(w, r, "/auth/login", http.StatusFound)
		return
	}

	http.SetCookie(w, &http.Cookie{Name: loginCookie, Path: "/auth", MaxAge: -1})

	sealed, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		http.Error(w, "invalid sign-in state", http.StatusBadRequest)
		return
	}

	data, err := s.sealer.open(sealed)
	if err != nil {
		http.Error(w, "invalid sign-in state", http.StatusBadRequest)
		return
	}

	var st loginState
	if err := json.Unmarshal(data, &st); err != nil || r.URL.Query().Get("state") != st.State {
		http.Error(w, "sign-in state does not match; start again", http.StatusBadRequest)
		return
	}

	if e := r.URL.Query().Get("error"); e != "" {
		http.Redirect(w, r, "/?signin_error=denied", http.StatusFound)
		return
	}

	id, err := s.upstream.exchange(r.Context(), r.URL.Query().Get("code"), st.Verifier, st.Nonce)
	if err != nil {
		s.log.WithError(err).Warn("Sign-in failed")
		http.Redirect(w, r, "/?signin_error=failed", http.StatusFound)

		return
	}

	session := randomToken(32)
	if err := s.store.createSession(r.Context(), sessionHash(session), id.Principal, time.Now().Add(sessionLifetime)); err != nil {
		s.serverError(w, err)
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: session, Path: "/", MaxAge: int(sessionLifetime.Seconds()),
		HttpOnly: true, Secure: s.secureCookies(), SameSite: http.SameSiteLaxMode,
	})

	http.Redirect(w, r, st.ReturnTo, http.StatusFound)
}

func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(csrfHeader) == "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "csrf", "message": "missing " + csrfHeader + " header"})
		return
	}

	if cookie, err := r.Cookie(sessionCookie); err == nil {
		_ = s.store.deleteSession(r.Context(), sessionHash(cookie.Value))
	}

	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) mountWebApp(r chi.Router) {
	if s.web == nil {
		r.Get("/", func(w http.ResponseWriter, _ *http.Request) {
			setFrameHeaders(w.Header())
			http.Error(w, "the web app is not built into this binary", http.StatusNotFound)
		})

		return
	}

	files := frameDenied(http.FileServer(http.FS(s.web)))

	index := func(w http.ResponseWriter, _ *http.Request) {
		data, err := fs.ReadFile(s.web, "index.html")
		if err != nil {
			http.Error(w, "web app missing", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		setFrameHeaders(w.Header())
		_, _ = w.Write(data)
	}

	r.Get("/assets/*", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		files.ServeHTTP(w, req)
	})

	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			http.NotFound(w, req)
			return
		}

		name := strings.TrimPrefix(path.Clean(req.URL.Path), "/")
		if name != "" && !strings.HasSuffix(name, "/") {
			if info, err := fs.Stat(s.web, name); err == nil && !info.IsDir() {
				files.ServeHTTP(w, req)
				return
			}
		}

		index(w, req)
	})
}
