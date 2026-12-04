package hosted

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"
)

var errUpstreamSessionEnded = errors.New("the person's sign-in has ended; they need to sign in to panda again")

type identity struct {
	Principal string
	Subject   string
	Username  string
	Name      string
	AvatarURL string
	Groups    []string
}

type identityClaims struct {
	Subject           string   `json:"sub"`
	PreferredUsername string   `json:"preferred_username"`
	Name              string   `json:"name"`
	Picture           string   `json:"picture"`
	Groups            []string `json:"groups"`
	PrincipalType     string   `json:"principal_type"`
	PrincipalID       string   `json:"principal_id"`
}

type upstreamToken struct {
	raw      string
	subject  string
	obtained time.Time
	expiry   time.Time
}

type upstream struct {
	issuer          string
	oauth           oauth2.Config
	provider        *oidc.Provider
	verifier        *oidc.IDTokenVerifier
	store           *store
	sealer          *sealer
	refreshInterval time.Duration

	mu     sync.Mutex
	tokens map[string]upstreamToken
	group  singleflight.Group
}

func newUpstream(ctx context.Context, cfg Config, s *store, seal *sealer) (*upstream, error) {
	provider, err := oidc.NewProvider(ctx, cfg.Upstream.IssuerURL)
	if err != nil {
		return nil, fmt.Errorf("discovering upstream issuer: %w", err)
	}

	return &upstream{
		issuer: cfg.Upstream.IssuerURL,
		oauth: oauth2.Config{
			ClientID:     cfg.Upstream.ClientID,
			ClientSecret: cfg.Upstream.ClientSecret,
			Endpoint:     provider.Endpoint(),
			RedirectURL:  cfg.BaseURL + "/auth/callback",
			Scopes:       cfg.Upstream.Scopes,
		},
		provider:        provider,
		verifier:        provider.Verifier(&oidc.Config{ClientID: cfg.Upstream.ClientID}),
		store:           s,
		sealer:          seal,
		refreshInterval: cfg.UpstreamRefreshInterval,
		tokens:          map[string]upstreamToken{},
	}, nil
}

func (u *upstream) authCodeURL(state, verifier, nonce string) string {
	return u.oauth.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce))
}

func (u *upstream) exchange(ctx context.Context, code, verifier, nonce string) (identity, error) {
	tok, err := u.oauth.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return identity{}, fmt.Errorf("exchanging code: %w", err)
	}

	rawID, _ := tok.Extra("id_token").(string)

	idToken, err := u.verifier.Verify(ctx, rawID)
	if err != nil {
		return identity{}, fmt.Errorf("verifying id token: %w", err)
	}

	if idToken.Nonce != nonce {
		return identity{}, errors.New("nonce mismatch")
	}

	var claims identityClaims
	if err := idToken.Claims(&claims); err != nil {
		return identity{}, err
	}

	id, err := u.identityFromClaims(claims)
	if err != nil {
		return identity{}, err
	}

	if tok.RefreshToken == "" {
		return identity{}, errors.New("the identity provider issued no refresh token; offline_access is required")
	}

	if err := u.store.upsertUser(ctx, user{
		Principal: id.Principal, Subject: id.Subject, Username: id.Username, Name: id.Name,
		AvatarURL: id.AvatarURL, Groups: id.Groups, UpstreamRefresh: u.sealer.seal([]byte(tok.RefreshToken)),
	}); err != nil {
		return identity{}, err
	}

	u.cache(id.Principal, tok, rawID)

	return id, nil
}

func (u *upstream) identityFromClaims(c identityClaims) (identity, error) {
	id := identity{
		Subject:   c.Subject,
		Username:  firstNonEmpty(c.PreferredUsername, c.Name, c.Subject),
		Name:      c.Name,
		AvatarURL: c.Picture,
		Groups:    c.Groups,
	}

	switch c.PrincipalType {
	case "user":
		if c.PrincipalID == "" {
			return identity{}, errors.New("principal_id is missing")
		}

		id.Principal = c.PrincipalID
	case "":
		id.Principal = u.issuer + "#" + c.Subject
	default:
		return identity{}, errors.New("only people can sign in to hosted panda")
	}

	return id, nil
}

func (u *upstream) cache(principal string, tok *oauth2.Token, rawID string) {
	raw := tok.AccessToken
	if strings.Count(raw, ".") != 2 {
		raw = rawID
	}

	u.mu.Lock()
	u.tokens[principal] = upstreamToken{raw: raw, subject: jwtSubject(raw), obtained: time.Now(), expiry: tok.Expiry}
	u.mu.Unlock()
}

func (u *upstream) forget(principal string) {
	u.mu.Lock()
	delete(u.tokens, principal)
	u.mu.Unlock()
}

func (u *upstream) token(ctx context.Context, principal string) (upstreamToken, error) {
	u.mu.Lock()
	tok, ok := u.tokens[principal]
	u.mu.Unlock()

	if ok && time.Since(tok.obtained) < u.refreshInterval && time.Until(tok.expiry) > time.Minute {
		return tok, nil
	}

	v, err, _ := u.group.Do(principal, func() (any, error) {
		return u.refresh(context.WithoutCancel(ctx), principal)
	})
	if err != nil {
		return upstreamToken{}, err
	}

	return v.(upstreamToken), nil
}

func (u *upstream) refresh(ctx context.Context, principal string) (upstreamToken, error) {
	rec, err := u.store.getUser(ctx, principal)
	if errors.Is(err, errNotFound) || (err == nil && rec.UpstreamRefresh == nil) {
		return upstreamToken{}, errUpstreamSessionEnded
	}

	if err != nil {
		return upstreamToken{}, err
	}

	refreshToken, err := u.sealer.open(rec.UpstreamRefresh)
	if err != nil {
		return upstreamToken{}, err
	}

	tok, err := u.oauth.TokenSource(ctx, &oauth2.Token{RefreshToken: string(refreshToken)}).Token()
	if err != nil {
		var retrieve *oauth2.RetrieveError
		if errors.As(err, &retrieve) && retrieve.ErrorCode == "invalid_grant" {
			u.forget(principal)

			if err := u.store.revokeUser(ctx, principal, "upstream_revoked"); err != nil {
				return upstreamToken{}, fmt.Errorf("ending a revoked person's access: %w", err)
			}

			return upstreamToken{}, errUpstreamSessionEnded
		}

		return upstreamToken{}, fmt.Errorf("refreshing upstream token: %w", err)
	}

	if tok.RefreshToken != "" && tok.RefreshToken != string(refreshToken) {
		if err := u.store.setUpstreamRefresh(ctx, principal, u.sealer.seal([]byte(tok.RefreshToken))); err != nil {
			return upstreamToken{}, err
		}
	}

	rawID, _ := tok.Extra("id_token").(string)

	id, err := u.refreshedIdentity(ctx, tok, rawID)
	if err != nil {
		return upstreamToken{}, err
	}

	if id.Principal != principal {
		return upstreamToken{}, errors.New("the identity provider returned a different person")
	}

	if err := u.store.updateIdentity(ctx, id); err != nil {
		return upstreamToken{}, err
	}

	u.cache(principal, tok, rawID)

	u.mu.Lock()
	defer u.mu.Unlock()

	return u.tokens[principal], nil
}

func (u *upstream) refreshedIdentity(ctx context.Context, tok *oauth2.Token, rawID string) (identity, error) {
	var claims identityClaims

	switch {
	case rawID != "":
		idToken, err := u.verifier.Verify(ctx, rawID)
		if err != nil {
			return identity{}, fmt.Errorf("verifying refreshed id token: %w", err)
		}

		if err := idToken.Claims(&claims); err != nil {
			return identity{}, err
		}
	case u.provider.UserInfoEndpoint() != "":
		info, err := u.provider.UserInfo(ctx, oauth2.StaticTokenSource(tok))
		if err != nil {
			return identity{}, fmt.Errorf("reading upstream userinfo: %w", err)
		}

		if err := info.Claims(&claims); err != nil {
			return identity{}, err
		}
	default:
		return identity{}, errors.New("the identity provider returned neither an id token nor a userinfo endpoint")
	}

	return u.identityFromClaims(claims)
}

func jwtSubject(raw string) string {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return ""
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}

	var claims struct {
		Subject string `json:"sub"`
	}

	_ = json.Unmarshal(payload, &claims)

	return claims.Subject
}
