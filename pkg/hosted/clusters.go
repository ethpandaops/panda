package hosted

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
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
	clusterSignInLifetime = 8 * time.Hour
	clusterRequestTimeout = 20 * time.Second
)

// clusterSignIns holds what people approved for one connection each. It lives in
// memory only, so nothing that reads the database can act on a cluster.
type clusterSignIns struct {
	log         logrus.FieldLogger
	cfg         *clusters.Config
	redirectURL string

	mu       sync.Mutex
	live     map[string]clusterSignIn
	provider *oidc.Provider
}

type clusterSignIn struct {
	principal string
	token     string
	expires   time.Time
}

func newClusterSignIns(log logrus.FieldLogger, cfg Config) *clusterSignIns {
	return &clusterSignIns{log: log, cfg: cfg.Clusters, redirectURL: cfg.BaseURL + clusterCallbackPath, live: map[string]clusterSignIn{}}
}

func (c *clusterSignIns) get(principal, grantID string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	signIn, ok := c.live[grantID]

	return signIn.token, ok && signIn.principal == principal && time.Now().Before(signIn.expires)
}

func (c *clusterSignIns) put(grantID string, signIn clusterSignIn) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.live[grantID] = signIn
}

func (c *clusterSignIns) take(grantID string) clusterSignIn {
	c.mu.Lock()
	defer c.mu.Unlock()

	signIn := c.live[grantID]
	delete(c.live, grantID)

	return signIn
}

func (c *clusterSignIns) all() map[string]clusterSignIn {
	c.mu.Lock()
	defer c.mu.Unlock()

	return maps.Clone(c.live)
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
		Scopes:       []string{oidc.ScopeOpenID},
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

	required := &grant.SignInRequired{URL: s.cfg.BaseURL + clusterSignInPath + "?connection=" + url.QueryEscape(grantID)}

	subject, ok := s.clusters.get(principal, grantID)
	if !ok {
		return "", required
	}

	token, err := s.clusters.exchange(ctx, subject, audience)
	if err != nil && strings.Contains(err.Error(), "invalid_grant") {
		s.log.WithError(err).WithField("connection", grantID).Info("The issuer refused a cluster sign-in")
		s.clusters.take(grantID)

		return "", required
	}

	return token, err
}

// dropEndedClusterSignIns forgets and revokes the sign-ins of connections that
// may no longer use them.
func (s *Service) dropEndedClusterSignIns(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), clusterRequestTimeout)
	defer cancel()

	for grantID, signIn := range s.clusters.all() {
		if time.Now().Before(signIn.expires) {
			if _, err := s.clusterGrant(ctx, signIn.principal, grantID); !errors.Is(err, errGrantInactive) {
				continue
			}
		}

		if err := s.clusters.revoke(ctx, s.clusters.take(grantID).token); err != nil {
			s.log.WithError(err).WithField("connection", grantID).Warn("Could not revoke an ended cluster sign-in at the issuer")
		}
	}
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

	signIn, err := s.finishClusterSignIn(r.Context(), u.user, st, r.URL.Query().Get("code"))
	if err != nil {
		s.log.WithError(err).WithField("connection", st.GrantID).Warn("Cluster sign-in failed")
		http.Redirect(w, r, clusterResultPath("failed"), http.StatusFound)

		return
	}

	s.clusters.put(st.GrantID, signIn)
	s.log.WithField("person", u.Username).WithField("connection", st.GrantID).WithField("expires", signIn.expires).Info("Cluster access approved")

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

func (s *Service) finishClusterSignIn(ctx context.Context, u user, st clusterLoginState, code string) (clusterSignIn, error) {
	provider, oauth, err := s.clusters.oauth(ctx)
	if err != nil {
		return clusterSignIn{}, err
	}

	tok, err := oauth.Exchange(ctx, code, oauth2.VerifierOption(st.Verifier))
	if err != nil {
		return clusterSignIn{}, fmt.Errorf("exchanging code: %w", err)
	}

	rawID, _ := tok.Extra("id_token").(string)

	id, err := provider.VerifierContext(ctx, &oidc.Config{ClientID: s.cfg.Clusters.ClientID}).Verify(ctx, rawID)
	if err != nil {
		return clusterSignIn{}, fmt.Errorf("verifying id token: %w", err)
	}

	switch {
	case id.Nonce != st.Nonce:
		return clusterSignIn{}, errors.New("nonce mismatch")
	case id.Subject != u.Subject:
		return clusterSignIn{}, errors.New("a different person approved cluster access")
	}

	if _, err := s.clusterGrant(ctx, u.Principal, st.GrantID); err != nil {
		return clusterSignIn{}, err
	}

	expires := time.Now().Add(clusterSignInLifetime)
	if !tok.Expiry.IsZero() && tok.Expiry.Before(expires) {
		expires = tok.Expiry
	}

	return clusterSignIn{principal: u.Principal, token: tok.AccessToken, expires: expires}, nil
}
