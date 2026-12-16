package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/golang-jwt/jwt/v5"
)

// DelegationHeader carries the delegation assertion that accompanies a
// user's token when an agent acts for them.
const DelegationHeader = "X-Panda-Delegation"

const (
	maxDelegationLifetime  = 5 * time.Minute
	maxDelegationClockSkew = 30 * time.Second
)

// DelegationClaims are the claims of a delegation assertion. Subject is the
// user's token subject and TokenHash binds the assertion to that exact token
// (base64url of its SHA-256, as in RFC 9449's ath).
type DelegationClaims struct {
	jwt.RegisteredClaims
	TokenHash   string               `json:"ath"`
	ClientID    string               `json:"client_id"`
	GrantID     string               `json:"grant_id"`
	Permissions DelegatedPermissions `json:"perm"`
}

type delegationVerifier struct {
	cfg  DelegationConfig
	keys oidc.KeySet
}

func newDelegationVerifier(ctx context.Context, cfg DelegationConfig) *delegationVerifier {
	return &delegationVerifier{cfg: cfg, keys: oidc.NewRemoteKeySet(ctx, cfg.JWKSURL)}
}

// TokenHash returns the ath value that binds an assertion to rawToken.
func TokenHash(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))

	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (v *delegationVerifier) verify(ctx context.Context, assertion, rawToken, subject string) (*Delegation, error) {
	payload, err := v.keys.VerifySignature(ctx, assertion)
	if err != nil {
		return nil, fmt.Errorf("signature: %w", err)
	}

	var claims DelegationClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("claims: %w", err)
	}

	now := time.Now()
	latestStart := now.Add(maxDelegationClockSkew)

	switch {
	case claims.Issuer != v.cfg.Issuer:
		return nil, errors.New("unexpected issuer")
	case !slices.Contains(claims.Audience, v.cfg.Audience):
		return nil, errors.New("unexpected audience")
	case claims.ExpiresAt == nil || !now.Before(claims.ExpiresAt.Time):
		return nil, errors.New("expired")
	case claims.IssuedAt == nil || claims.IssuedAt.After(latestStart):
		return nil, errors.New("issued in the future")
	case claims.NotBefore != nil && claims.NotBefore.After(latestStart):
		return nil, errors.New("not yet valid")
	case !claims.ExpiresAt.After(claims.IssuedAt.Time):
		return nil, errors.New("expires before it is issued")
	case claims.ExpiresAt.Sub(claims.IssuedAt.Time) > maxDelegationLifetime:
		return nil, errors.New("lifetime too long")
	case claims.Subject == "" || claims.Subject != subject:
		return nil, errors.New("subject does not match the token")
	case claims.TokenHash != TokenHash(rawToken):
		return nil, errors.New("not bound to this token")
	case claims.ClientID == "" || claims.GrantID == "":
		return nil, errors.New("client_id and grant_id are required")
	}

	return &Delegation{Client: claims.ClientID, Grant: claims.GrantID, Permissions: claims.Permissions}, nil
}
