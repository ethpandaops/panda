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
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"

	"github.com/ethpandaops/panda/pkg/clusters"
)

var (
	errUpstreamSessionEnded = errors.New("the person's sign-in has ended; they need to sign in to panda again")
	errUpstreamNoBearer     = errors.New("the identity provider issued no usable token; the person needs to sign in to panda again")
)

const upstreamRefreshTimeout = 20 * time.Second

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
	clusters        *clusters.Config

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
		clusters:        cfg.Clusters,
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

	bearer, expiry, ok := upstreamBearer(tok, rawID, "", nil, time.Now())
	if !ok {
		return identity{}, errUpstreamNoBearer
	}

	if err := u.store.upsertUser(ctx, user{
		Principal: id.Principal, Subject: id.Subject, Username: id.Username, Name: id.Name,
		AvatarURL: id.AvatarURL, Groups: id.Groups, UpstreamRefresh: u.sealer.seal([]byte(tok.RefreshToken)),
		UpstreamBearer: u.sealer.seal([]byte(bearer)), BearerExpiry: expiry,
	}); err != nil {
		return identity{}, err
	}

	if err := u.endClusterAccess(ctx, u.store.db, id); err != nil {
		return identity{}, err
	}

	u.cache(id.Principal, newUpstreamToken(bearer, time.Now(), expiry))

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

// endClusterAccess ends what a person approved once they are outside the groups
// that may use it, so that joining again takes a new approval.
func (u *upstream) endClusterAccess(ctx context.Context, db execer, id identity) error {
	if u.clusters.Admits(id.Groups) {
		return nil
	}

	return endClusterSignIns(ctx, db, id.Principal)
}

func newUpstreamToken(bearer string, obtained, expiry time.Time) upstreamToken {
	return upstreamToken{raw: bearer, subject: jwtSubject(bearer), obtained: obtained, expiry: expiry}
}

func (u *upstream) cache(principal string, tok upstreamToken) {
	u.mu.Lock()
	u.tokens[principal] = tok
	u.mu.Unlock()
}

func upstreamBearer(tok *oauth2.Token, rawID, previous string, previousExpiry *time.Time, now time.Time) (string, time.Time, bool) {
	switch {
	case isJWT(tok.AccessToken):
		return tok.AccessToken, jwtExpiry(tok.AccessToken, tok.Expiry), true
	case rawID != "":
		return rawID, jwtExpiry(rawID, tok.Expiry), true
	case previous != "" && previousExpiry != nil && previousExpiry.After(now.Add(time.Minute)):
		return previous, *previousExpiry, true
	default:
		return "", time.Time{}, false
	}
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
	ctx, cancel := context.WithTimeout(ctx, upstreamRefreshTimeout)
	defer cancel()

	var (
		tok     upstreamToken
		outcome error
	)

	if err := u.store.withUpstreamLock(ctx, principal, func(tx pgx.Tx) error {
		tok, outcome = u.refreshLocked(ctx, tx, principal)
		return nil
	}); err != nil {
		return upstreamToken{}, err
	}

	if outcome != nil {
		if errors.Is(outcome, errUpstreamSessionEnded) {
			u.forget(principal)
		}

		return upstreamToken{}, outcome
	}

	u.cache(principal, tok)

	return tok, nil
}

func (u *upstream) refreshLocked(ctx context.Context, tx pgx.Tx, principal string) (upstreamToken, error) {
	st, err := loadUpstreamState(ctx, tx, principal)
	if errors.Is(err, errNotFound) || (err == nil && st.Refresh == nil) {
		return upstreamToken{}, errUpstreamSessionEnded
	}

	if err != nil {
		return upstreamToken{}, err
	}

	now := time.Now()

	if st.RefreshedAt != nil && now.Sub(*st.RefreshedAt) < u.refreshInterval {
		if st.Bearer == nil {
			return upstreamToken{}, errUpstreamNoBearer
		}

		if st.BearerExpiry != nil && st.BearerExpiry.After(now.Add(time.Minute)) {
			if bearer, err := u.sealer.open(st.Bearer); err == nil {
				return newUpstreamToken(string(bearer), *st.RefreshedAt, *st.BearerExpiry), nil
			}
		}
	}

	sent, err := u.sealer.open(st.Refresh)
	if err != nil {
		return upstreamToken{}, err
	}

	tok, err := u.oauth.TokenSource(ctx, &oauth2.Token{RefreshToken: string(sent)}).Token()
	if err != nil {
		var retrieve *oauth2.RetrieveError
		if !errors.As(err, &retrieve) || retrieve.ErrorCode != "invalid_grant" {
			return upstreamToken{}, fmt.Errorf("refreshing upstream token: %w", err)
		}

		current, err := loadUpstreamState(ctx, tx, principal)
		if err != nil {
			return upstreamToken{}, err
		}

		if stored, err := u.sealer.open(current.Refresh); current.Refresh == nil || err != nil || string(stored) != string(sent) {
			return upstreamToken{}, errors.New("the upstream refresh token changed while it was being refreshed")
		}

		if err := revokeUser(ctx, tx, principal, "upstream_revoked"); err != nil {
			return upstreamToken{}, fmt.Errorf("ending a revoked person's access: %w", err)
		}

		return upstreamToken{}, errUpstreamSessionEnded
	}

	refresh := u.sealer.seal(sent)
	if tok.RefreshToken != "" && tok.RefreshToken != string(sent) {
		refresh = u.sealer.seal([]byte(tok.RefreshToken))
	}

	rawID, _ := tok.Extra("id_token").(string)

	id, err := u.refreshedIdentity(ctx, tok, rawID)
	if err == nil && id.Principal != principal {
		err = errors.New("the identity provider returned a different person")
	}

	if err != nil {
		if saveErr := saveUpstreamRefresh(ctx, tx, principal, refresh); saveErr != nil {
			return upstreamToken{}, saveErr
		}

		return upstreamToken{}, err
	}

	if err := updateIdentity(ctx, tx, id); err != nil {
		return upstreamToken{}, err
	}

	if err := u.endClusterAccess(ctx, tx, id); err != nil {
		return upstreamToken{}, err
	}

	var previous string
	if plain, err := u.sealer.open(st.Bearer); st.Bearer != nil && err == nil {
		previous = string(plain)
	}

	bearer, expiry, ok := upstreamBearer(tok, rawID, previous, st.BearerExpiry, now)
	if !ok {
		if err := saveUpstreamTokens(ctx, tx, principal, refresh, nil, nil); err != nil {
			return upstreamToken{}, err
		}

		return upstreamToken{}, errUpstreamNoBearer
	}

	if err := saveUpstreamTokens(ctx, tx, principal, refresh, u.sealer.seal([]byte(bearer)), &expiry); err != nil {
		return upstreamToken{}, err
	}

	return newUpstreamToken(bearer, now, expiry), nil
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

type jwtClaims struct {
	Subject string `json:"sub"`
	Expiry  int64  `json:"exp"`
}

func parseJWTClaims(raw string) (jwtClaims, bool) {
	var claims jwtClaims

	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return claims, false
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return claims, false
	}

	return claims, json.Unmarshal(payload, &claims) == nil
}

func isJWT(raw string) bool {
	_, ok := parseJWTClaims(raw)

	return ok
}

func jwtSubject(raw string) string {
	claims, _ := parseJWTClaims(raw)

	return claims.Subject
}

func jwtExpiry(raw string, fallback time.Time) time.Time {
	if claims, ok := parseJWTClaims(raw); ok && claims.Expiry > 0 {
		return time.Unix(claims.Expiry, 0)
	}

	return fallback
}
