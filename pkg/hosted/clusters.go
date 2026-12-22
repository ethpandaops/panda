package hosted

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5"
	"github.com/sirupsen/logrus"
	"golang.org/x/oauth2"

	"github.com/ethpandaops/panda/pkg/auth/client"
	"github.com/ethpandaops/panda/pkg/clusters"
	"github.com/ethpandaops/panda/pkg/grant"
)

const (
	clusterSignInPath     = "/auth/clusters"
	clusterCallbackPath   = clusterSignInPath + "/callback"
	clusterCookie         = "panda_clusters"
	clusterRequestTimeout = 20 * time.Second
	clusterExpiryMargin   = 2 * time.Minute
)

var errNoClusterSignIn = errors.New("no cluster sign-in")

// clusterSignIns holds what people approved, for one connection each. The
// issuer decides how long that lasts.
type clusterSignIns struct {
	log         logrus.FieldLogger
	cfg         *clusters.Config
	redirectURL string
	store       *store
	sealer      *sealer

	mu       sync.Mutex
	access   map[string]clusterAccessToken
	provider *oidc.Provider
}

type clusterAccessToken struct {
	principal string
	token     string
	expires   time.Time
}

// clusterSignIn is stored sealed. It names its connection, so a row copied to
// another connection doesn't work there.
type clusterSignIn struct {
	Principal string `json:"p"`
	GrantID   string `json:"g"`
	Refresh   string `json:"r"`
}

func newClusterSignIns(log logrus.FieldLogger, cfg Config, st *store) (*clusterSignIns, error) {
	c := &clusterSignIns{
		log: log, cfg: cfg.Clusters, redirectURL: cfg.BaseURL + clusterCallbackPath, store: st, access: map[string]clusterAccessToken{},
	}

	if c.cfg == nil {
		return c, nil
	}

	key, err := base64.StdEncoding.DecodeString(c.cfg.EncryptionKey)
	if err != nil {
		return nil, err
	}

	c.sealer, err = newSealer(key)

	return c, err
}

func (c *clusterSignIns) cached(principal, grantID string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	access, ok := c.access[grantID]

	return access.token, ok && access.principal == principal && time.Now().Add(clusterExpiryMargin).Before(access.expires)
}

func (c *clusterSignIns) cache(signIn clusterSignIn, tok *oauth2.Token) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.access[signIn.GrantID] = clusterAccessToken{principal: signIn.Principal, token: tok.AccessToken, expires: tok.Expiry}
}

func (c *clusterSignIns) uncache(grantID string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	delete(c.access, grantID)
}

func (c *clusterSignIns) seal(signIn clusterSignIn) []byte {
	data, _ := json.Marshal(signIn)

	return c.sealer.seal(data)
}

func (c *clusterSignIns) open(principal, grantID string, sealed []byte) (clusterSignIn, error) {
	var signIn clusterSignIn

	data, err := c.sealer.open(sealed)
	if err != nil {
		return signIn, err
	}

	if err := json.Unmarshal(data, &signIn); err != nil {
		return signIn, err
	}

	if signIn.Principal != principal || signIn.GrantID != grantID {
		return signIn, errors.New("the stored cluster sign-in belongs to another connection")
	}

	return signIn, nil
}

func (c *clusterSignIns) save(ctx context.Context, signIn clusterSignIn, tok *oauth2.Token) error {
	signIn.Refresh = tok.RefreshToken
	if err := putClusterSignIn(ctx, c.store.db, signIn.GrantID, c.seal(signIn)); err != nil {
		return err
	}

	c.cache(signIn, tok)

	return nil
}

// accessToken returns a sign-in's current access token, or a new one when stale
// is the current one. Refresh tokens work once, so the stored one stays locked
// until its successor is saved.
func (c *clusterSignIns) accessToken(ctx context.Context, principal, grantID, stale string) (string, error) {
	if live, err := c.store.hasClusterSignIn(ctx, grantID); err != nil || !live {
		return "", errors.Join(err, errNoClusterSignIn)
	}

	if token, ok := c.cached(principal, grantID); ok && token != stale {
		return token, nil
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), clusterRequestTimeout)
	defer cancel()

	_, oauth, err := c.oauth(ctx)
	if err != nil {
		return "", err
	}

	var (
		token   string
		outcome error
	)

	err = c.store.withClusterSignIn(ctx, grantID, func(tx pgx.Tx, sealed []byte, ended bool) error {
		if ended {
			outcome = errNoClusterSignIn

			return nil
		}

		if current, ok := c.cached(principal, grantID); ok && current != stale {
			token = current

			return nil
		}

		signIn, err := c.open(principal, grantID, sealed)
		if err != nil {
			c.log.WithError(err).WithField("connection", grantID).Warn("Can't read a stored cluster sign-in; it needs a new approval")

			outcome = errNoClusterSignIn

			return nil
		}

		tok, err := oauth.TokenSource(ctx, &oauth2.Token{RefreshToken: signIn.Refresh}).Token()

		var refused *oauth2.RetrieveError
		if errors.As(err, &refused) && refused.ErrorCode == "invalid_grant" {
			outcome = errNoClusterSignIn

			c.uncache(grantID)

			return deleteClusterSignIn(ctx, tx, grantID)
		}

		if err != nil {
			return fmt.Errorf("refreshing a cluster sign-in: %w", err)
		}

		signIn.Refresh = tok.RefreshToken
		if err := putClusterSignIn(ctx, tx, grantID, c.seal(signIn)); err != nil {
			return err
		}

		c.cache(signIn, tok)
		token = tok.AccessToken

		return nil
	})
	if errors.Is(err, errNotFound) {
		c.uncache(grantID)

		return "", errNoClusterSignIn
	}

	return token, errors.Join(err, outcome)
}

func (c *clusterSignIns) oauth(ctx context.Context) (*oidc.Provider, *oauth2.Config, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.provider == nil {
		provider, err := oidc.NewProvider(ctx, c.cfg.IssuerURL)
		if err != nil {
			return nil, nil, fmt.Errorf("discovering the cluster sign-in issuer: %w", err)
		}

		c.provider = provider
	}

	return c.provider, &oauth2.Config{
		ClientID:     c.cfg.ClientID,
		ClientSecret: c.cfg.ClientSecret,
		Endpoint:     c.provider.Endpoint(),
		RedirectURL:  c.redirectURL,
		Scopes:       []string{oidc.ScopeOpenID, oidc.ScopeOfflineAccess},
	}, nil
}

func (c *clusterSignIns) exchange(ctx context.Context, subject, audience string) (string, error) {
	tokens, err := client.New(c.log, client.Config{
		IssuerURL: c.cfg.IssuerURL, ClientID: c.cfg.ClientID, ClientSecret: c.cfg.ClientSecret, Scopes: c.cfg.EffectiveScopes(),
	}).ExchangeToken(ctx, client.TokenExchange{
		SubjectToken: subject, SubjectTokenType: client.TokenTypeAccessToken, Audience: audience,
	})
	if err != nil {
		return "", err
	}

	return tokens.AccessToken, nil
}

func (c *clusterSignIns) revoke(ctx context.Context, token string) error {
	provider, _, err := c.oauth(ctx)
	if err != nil {
		return err
	}

	var endpoints struct {
		Revocation string `json:"revocation_endpoint"`
	}

	if err := provider.Claims(&endpoints); err != nil || endpoints.Revocation == "" {
		return errors.Join(err, errors.New("the issuer has no revocation endpoint"))
	}

	form := url.Values{"token": {token}, "client_id": {c.cfg.ClientID}, "client_secret": {c.cfg.ClientSecret}}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoints.Revocation, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := noRedirects.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the issuer answered a revocation with status %d", resp.StatusCode)
	}

	return nil
}

var noRedirects = &http.Client{
	Timeout:       clusterRequestTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// permitted is what the connection may do now: cluster access goes when its
// person leaves the groups that may use it.
func (s *Service) permitted(g grantRecord) Permissions {
	p := g.Permissions
	if !s.cfg.Clusters.Admits(g.Groups) {
		p.Features = slices.DeleteFunc(slices.Clone(p.Features), func(f string) bool { return f == grant.FeatureClusters })
	}

	return p
}

func (s *Service) clusterGrant(ctx context.Context, principal, grantID string) (grantRecord, error) {
	g, err := s.activeGrant(ctx, principal, grantID)
	if err == nil && !s.permitted(g).Feature(grant.FeatureClusters) {
		err = errGrantInactive
	}

	return g, err
}

func (s *Service) clusterToken(ctx context.Context, principal, grantID, audience string) (string, error) {
	if _, err := s.clusterGrant(ctx, principal, grantID); err != nil {
		return "", err
	}

	var used string

	for range 2 {
		subject, err := s.clusters.accessToken(ctx, principal, grantID, used)
		if errors.Is(err, errNoClusterSignIn) {
			break
		}

		if err != nil {
			return "", err
		}

		token, err := s.clusters.exchange(ctx, subject, audience)
		if err == nil || !strings.Contains(err.Error(), "invalid_grant") {
			return token, err
		}

		s.log.WithError(err).WithField("connection", grantID).Info("The issuer refused a cluster sign-in")

		used = subject
	}

	return "", &clusters.SignInRequired{URL: s.cfg.BaseURL + "/auth/login?return_to=" +
		url.QueryEscape(clusterSignInPath+"?connection="+url.QueryEscape(grantID))}
}

// recheckClusterHolders reads the current groups of everyone with a cluster
// sign-in, which ends the sign-ins of those who may no longer use them.
func (s *Service) recheckClusterHolders(ctx context.Context) {
	if s.cfg.Clusters == nil {
		return
	}

	held, err := s.store.clusterSignInHolders(ctx)
	if err != nil {
		s.log.WithError(err).Warn("Could not list cluster sign-ins")
		return
	}

	for _, h := range held {
		if err := s.revalidate(ctx, h.Principal); err != nil && ctx.Err() == nil {
			s.log.WithError(err).WithField("connection", h.GrantID).Warn("Could not check who holds a cluster sign-in")
		}
	}

	s.dropEndedClusterSignIns(ctx)
}

// clusterPeopleOnly hides next from everyone who may not use cluster access: to
// them it answers as a path that doesn't exist, as on a server without it.
func (s *Service) clusterPeopleOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if cookie, err := r.Cookie(sessionCookie); err == nil {
			if principal, err := s.store.sessionPrincipal(r.Context(), sessionHash(cookie.Value)); err == nil {
				if u, err := s.store.getUser(r.Context(), principal); err == nil && s.cfg.Clusters.Admits(u.Groups) {
					frameDenied(s.requireSession(next)).ServeHTTP(w, r)
					return
				}
			}
		}

		s.unknownPath(w, r)
	}
}

// dropEndedClusterSignIns forgets and revokes the sign-ins of connections that
// may no longer use them.
func (s *Service) dropEndedClusterSignIns(ctx context.Context) {
	if s.cfg.Clusters == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), clusterRequestTimeout)
	defer cancel()

	held, err := s.store.clusterSignInHolders(ctx)
	if err != nil {
		s.log.WithError(err).Warn("Could not list cluster sign-ins")
		return
	}

	for _, h := range held {
		if _, err := s.clusterGrant(ctx, h.Principal, h.GrantID); !h.Ended && !errors.Is(err, errGrantInactive) {
			continue
		}

		if err := s.clusters.drop(ctx, h.Principal, h.GrantID); err != nil {
			s.log.WithError(err).WithField("connection", h.GrantID).Warn("Could not revoke an ended cluster sign-in at the issuer")
		}
	}
}

// drop revokes a sign-in and then deletes it. When the issuer can't be reached
// the sign-in stays stored, so that the next sweep revokes it.
func (c *clusterSignIns) drop(ctx context.Context, principal, grantID string) error {
	err := c.store.withClusterSignIn(ctx, grantID, func(tx pgx.Tx, sealed []byte, _ bool) error {
		c.uncache(grantID)

		if signIn, err := c.open(principal, grantID, sealed); err != nil {
			c.log.WithError(err).WithField("connection", grantID).Warn("Deleting a cluster sign-in that can't be read")
		} else if err := c.revoke(ctx, signIn.Refresh); err != nil {
			return err
		}

		return deleteClusterSignIn(ctx, tx, grantID)
	})
	if errors.Is(err, errNotFound) {
		return nil
	}

	return err
}

type clusterLoginState struct {
	loginState
	Principal string `json:"p"`
	GrantID   string `json:"g"`
}

func (s *Service) handleClusterSignIn(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)

	g, err := s.clusterGrant(r.Context(), u.Principal, r.URL.Query().Get("connection"))
	if err != nil {
		http.Error(w, "this connection has ended or isn't yours", http.StatusNotFound)
		return
	}

	_, oauth, err := s.clusters.oauth(r.Context())
	if err != nil {
		s.log.WithError(err).Warn("Cluster sign-in is unavailable")
		http.Redirect(w, r, clusterResultPath("failed"), http.StatusFound)

		return
	}

	st := clusterLoginState{
		loginState: loginState{State: randomToken(16), Verifier: randomToken(32), Nonce: randomToken(16)},
		Principal:  u.Principal, GrantID: g.ID,
	}

	data, _ := json.Marshal(st)

	http.SetCookie(w, &http.Cookie{
		Name: clusterCookie, Value: base64.RawURLEncoding.EncodeToString(s.sealer.seal(data)),
		Path: clusterSignInPath, MaxAge: 600, HttpOnly: true, Secure: s.secureCookies(), SameSite: http.SameSiteLaxMode,
	})

	http.Redirect(w, r, oauth.AuthCodeURL(st.State, oauth2.S256ChallengeOption(st.Verifier), oidc.Nonce(st.Nonce)), http.StatusFound)
}

func clusterResultPath(result string) string {
	return "/connections?clusters=" + result
}

func (s *Service) handleClusterCallback(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: clusterCookie, Path: clusterSignInPath, MaxAge: -1})

	u := currentUser(r)

	st, ok := s.clusterLoginState(r)
	if !ok || st.Principal != u.Principal {
		http.Error(w, "this sign-in doesn't match the one you started; start again", http.StatusBadRequest)
		return
	}

	if r.URL.Query().Has("error") {
		http.Redirect(w, r, clusterResultPath("denied"), http.StatusFound)
		return
	}

	if err := s.finishClusterSignIn(r.Context(), u.user, st, r.URL.Query().Get("code")); err != nil {
		s.log.WithError(err).WithField("connection", st.GrantID).Warn("Cluster sign-in failed")
		http.Redirect(w, r, clusterResultPath("failed"), http.StatusFound)

		return
	}

	s.log.WithField("person", u.Username).WithField("connection", st.GrantID).Info("Cluster access approved")

	http.Redirect(w, r, clusterResultPath("ready"), http.StatusFound)
}

func (s *Service) clusterLoginState(r *http.Request) (clusterLoginState, bool) {
	var st clusterLoginState

	cookie, err := r.Cookie(clusterCookie)
	if err != nil {
		return st, false
	}

	sealed, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return st, false
	}

	data, err := s.sealer.open(sealed)

	return st, err == nil && json.Unmarshal(data, &st) == nil && st.State != "" && r.URL.Query().Get("state") == st.State
}

func (s *Service) finishClusterSignIn(ctx context.Context, u user, st clusterLoginState, code string) error {
	provider, oauth, err := s.clusters.oauth(ctx)
	if err != nil {
		return err
	}

	tok, err := oauth.Exchange(ctx, code, oauth2.VerifierOption(st.Verifier))
	if err != nil {
		return fmt.Errorf("exchanging code: %w", err)
	}

	rawID, _ := tok.Extra("id_token").(string)

	id, err := provider.VerifierContext(ctx, &oidc.Config{ClientID: s.cfg.Clusters.ClientID}).Verify(ctx, rawID)
	if err != nil {
		return fmt.Errorf("verifying id token: %w", err)
	}

	switch {
	case id.Nonce != st.Nonce:
		return errors.New("nonce mismatch")
	case id.Subject != u.Subject:
		return errors.New("a different person approved cluster access")
	}

	if _, err := s.clusterGrant(ctx, u.Principal, st.GrantID); err != nil {
		return err
	}

	if tok.RefreshToken == "" {
		return errors.New("the issuer issued no refresh token; the client needs offline_access")
	}

	if err := s.clusters.drop(ctx, u.Principal, st.GrantID); err != nil {
		return fmt.Errorf("revoking the sign-in this one replaces: %w", err)
	}

	return s.clusters.save(ctx, clusterSignIn{Principal: u.Principal, GrantID: st.GrantID}, tok)
}
