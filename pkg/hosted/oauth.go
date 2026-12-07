package hosted

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
)

const (
	authRequestTTL = 10 * time.Minute
	authCodeTTL    = 2 * time.Minute
	deviceClientID = "panda-agent"
	consentPath    = "/consent/"
	pandaScope     = "panda"
)

const (
	clientKindMetadata   = "client_metadata"
	clientKindRegistered = "registered"
	clientKindDevice     = "device"
)

type authRequest struct {
	ID            string              `json:"id"`
	ClientID      string              `json:"client_id"`
	RedirectURI   string              `json:"redirect_uri"`
	State         string              `json:"state"`
	Nonce         string              `json:"nonce"`
	Scopes        []string            `json:"scopes"`
	ResponseType  oidc.ResponseType   `json:"response_type"`
	ResponseMode  oidc.ResponseMode   `json:"response_mode"`
	CodeChallenge *oidc.CodeChallenge `json:"code_challenge,omitempty"`
	ExpiresAt     time.Time           `json:"expires_at"`
	AuthTime      time.Time           `json:"auth_time"`
	Status        string              `json:"-"`
	Principal     string              `json:"-"`
	GrantID       string              `json:"-"`
	codeHash      []byte
}

func (r *authRequest) GetID() string                         { return r.ID }
func (r *authRequest) GetACR() string                        { return "" }
func (r *authRequest) GetAMR() []string                      { return []string{"federated"} }
func (r *authRequest) GetAudience() []string                 { return []string{r.ClientID} }
func (r *authRequest) GetAuthTime() time.Time                { return r.AuthTime }
func (r *authRequest) GetClientID() string                   { return r.ClientID }
func (r *authRequest) GetCodeChallenge() *oidc.CodeChallenge { return r.CodeChallenge }
func (r *authRequest) GetNonce() string                      { return r.Nonce }
func (r *authRequest) GetRedirectURI() string                { return r.RedirectURI }
func (r *authRequest) GetResponseType() oidc.ResponseType    { return r.ResponseType }
func (r *authRequest) GetResponseMode() oidc.ResponseMode    { return r.ResponseMode }
func (r *authRequest) GetScopes() []string                   { return r.Scopes }
func (r *authRequest) GetState() string                      { return r.State }

// GetSubject is the grant, not the person: zitadel/oidc encodes opaque access
// tokens as "<tokenID>:<subject>" and splits on ":", which principals contain.
// ID tokens and userinfo resolve the person from the grant.
func (r *authRequest) GetSubject() string { return r.GrantID }
func (r *authRequest) Done() bool         { return r.Status == authApproved }

type refreshRequest struct {
	grant    grantRecord
	family   string
	amr      []string
	authTime time.Time
	scopes   []string
}

func (r *refreshRequest) GetAMR() []string            { return r.amr }
func (r *refreshRequest) GetAudience() []string       { return []string{r.grant.ClientID} }
func (r *refreshRequest) GetAuthTime() time.Time      { return r.authTime }
func (r *refreshRequest) GetClientID() string         { return r.grant.ClientID }
func (r *refreshRequest) GetScopes() []string         { return r.scopes }
func (r *refreshRequest) GetSubject() string          { return r.grant.ID }
func (r *refreshRequest) SetCurrentScopes(s []string) { r.scopes = s }

type opClient struct {
	rec clientRecord
}

func (c opClient) GetID() string                    { return c.rec.ID }
func (c opClient) RedirectURIs() []string           { return registeredRedirectURIs(c.rec.RedirectURIs) }
func (c opClient) PostLogoutRedirectURIs() []string { return nil }
func (c opClient) AuthMethod() oidc.AuthMethod      { return oidc.AuthMethod(c.rec.AuthMethod) }
func (c opClient) LoginURL(id string) string        { return consentPath + id }
func (c opClient) AccessTokenType() op.AccessTokenType {
	return op.AccessTokenTypeBearer
}
func (c opClient) IDTokenLifetime() time.Duration { return time.Hour }
func (c opClient) DevMode() bool                  { return false }
func (c opClient) ClockSkew() time.Duration       { return 0 }
func (c opClient) IDTokenUserinfoClaimsAssertion() bool {
	return false
}

func (c opClient) ApplicationType() op.ApplicationType {
	if c.AuthMethod() == oidc.AuthMethodNone {
		return op.ApplicationTypeNative
	}

	return op.ApplicationTypeWeb
}

func (c opClient) ResponseTypes() []oidc.ResponseType {
	return []oidc.ResponseType{oidc.ResponseTypeCode}
}

func (c opClient) GrantTypes() []oidc.GrantType {
	if c.rec.Kind == clientKindDevice {
		return []oidc.GrantType{oidc.GrantTypeDeviceCode, oidc.GrantTypeRefreshToken}
	}

	return []oidc.GrantType{oidc.GrantTypeCode, oidc.GrantTypeRefreshToken}
}

func (c opClient) RestrictAdditionalIdTokenScopes() func([]string) []string {
	return func(scopes []string) []string { return scopes }
}

func (c opClient) RestrictAdditionalAccessTokenScopes() func([]string) []string {
	return func(scopes []string) []string { return scopes }
}

func (c opClient) IsScopeAllowed(scope string) bool {
	return scope == pandaScope
}

type opStorage struct {
	store      *store
	key        *signingKey
	clients    *clientResolver
	crypto     op.Crypto
	idleExpiry time.Duration
	tokenTTL   time.Duration
}

var _ op.Storage = (*opStorage)(nil)

// zitadel/oidc hands the token endpoint a DeviceAuthorizationState it
// defines, so the device code being redeemed travels on the request context.
type tokenScratchKey struct{}

type tokenScratch struct {
	deviceHash []byte
}

func withTokenScratch(ctx context.Context) context.Context {
	return context.WithValue(ctx, tokenScratchKey{}, &tokenScratch{})
}

func scratchFrom(ctx context.Context) *tokenScratch {
	s, _ := ctx.Value(tokenScratchKey{}).(*tokenScratch)

	return s
}

func (s *opStorage) CreateAuthRequest(ctx context.Context, req *oidc.AuthRequest, _ string) (op.AuthRequest, error) {
	client, err := s.clients.resolve(ctx, req.ClientID)
	if err != nil {
		return nil, oidc.ErrInvalidRequestRedirectURI().WithDescription("unknown client").WithParent(err)
	}

	if !redirectAllowed(client.RedirectURIs, req.RedirectURI) {
		return nil, oidc.ErrInvalidRequestRedirectURI().WithDescription("redirect_uri is not registered for this client")
	}

	if req.ResponseType != oidc.ResponseTypeCode || (req.ResponseMode != "" && req.ResponseMode != oidc.ResponseModeQuery) {
		return nil, oidc.ErrInvalidRequest().WithDescription("only response_type code with response_mode query is supported")
	}

	if req.CodeChallenge == "" || req.CodeChallengeMethod != oidc.CodeChallengeMethodS256 {
		return nil, oidc.ErrInvalidRequest().WithDescription("PKCE with code_challenge_method S256 is required")
	}

	if slices.Contains(req.Prompt, oidc.PromptNone) {
		return nil, oidc.ErrLoginRequired()
	}

	r := &authRequest{
		ID:            randomToken(18),
		ClientID:      req.ClientID,
		RedirectURI:   req.RedirectURI,
		State:         req.State,
		Nonce:         req.Nonce,
		ResponseType:  req.ResponseType,
		ResponseMode:  req.ResponseMode,
		ExpiresAt:     time.Now().Add(authRequestTTL),
		Scopes:        requestedStandardScopes(req.Scopes),
		CodeChallenge: &oidc.CodeChallenge{Challenge: req.CodeChallenge, Method: req.CodeChallengeMethod},
		Status:        authPending,
	}

	return r, s.store.putAuthRequest(ctx, r)
}

func requestedStandardScopes(requested []string) []string {
	out := []string{}

	for _, scope := range []string{oidc.ScopeOfflineAccess, oidc.ScopeOpenID, pandaScope} {
		if slices.Contains(requested, scope) {
			out = append(out, scope)
		}
	}

	return out
}

func (s *opStorage) AuthRequestByID(ctx context.Context, id string) (op.AuthRequest, error) {
	return s.store.getAuthRequest(ctx, id)
}

func (s *opStorage) AuthRequestByCode(ctx context.Context, code string) (op.AuthRequest, error) {
	return s.store.authRequestByCode(ctx, authCodeHash(code))
}

func (s *opStorage) SaveAuthCode(ctx context.Context, id, code string) error {
	return s.store.saveAuthCode(ctx, id, authCodeHash(code), time.Now().Add(authCodeTTL))
}

func (s *opStorage) DeleteAuthRequest(ctx context.Context, id string) error {
	return s.store.deleteAuthRequest(ctx, id)
}

func (s *opStorage) CreateAccessToken(ctx context.Context, request op.TokenRequest) (string, time.Time, error) {
	id, _, expires, err := s.issue(ctx, request, false, "")

	return id, expires, err
}

func (s *opStorage) CreateAccessAndRefreshTokens(ctx context.Context, request op.TokenRequest, currentRefreshToken string) (string, string, time.Time, error) {
	return s.issue(ctx, request, true, currentRefreshToken)
}

func (s *opStorage) issue(ctx context.Context, request op.TokenRequest, withRefresh bool, currentRefreshToken string) (string, string, time.Time, error) {
	var (
		consume consumeFunc
		rec     refreshRecord
	)

	switch r := request.(type) {
	case *authRequest:
		if r.codeHash == nil {
			return "", "", time.Time{}, oidc.ErrInvalidGrant().WithDescription("the request was not approved")
		}

		consume = consumeAuthCode(r.codeHash)
		rec = refreshRecord{Family: randomToken(12), AMR: r.GetAMR(), AuthTime: r.AuthTime}
	case *op.DeviceAuthorizationState:
		scratch := scratchFrom(ctx)
		if scratch == nil || scratch.deviceHash == nil {
			return "", "", time.Time{}, oidc.ErrInvalidGrant().WithDescription("device authorization has no grant")
		}

		consume = consumeDeviceCode(scratch.deviceHash, r.ClientID)
		rec = refreshRecord{Family: randomToken(12), AMR: r.AMR, AuthTime: r.AuthTime}
	case *refreshRequest:
		consume = consumeRefreshToken(hashToken(currentRefreshToken), r.grant.ID)
		rec = refreshRecord{Family: r.family, AMR: r.amr, AuthTime: r.authTime}
	default:
		return "", "", time.Time{}, fmt.Errorf("unsupported token request %T", request)
	}

	t := tokenIssue{AccessID: randomToken(18), AccessExpires: time.Now().Add(s.tokenTTL)}

	var refresh string
	if withRefresh {
		refresh = randomToken(32)
		rec.Hash = hashToken(refresh)
		t.Refresh = &rec
	}

	err := s.store.issueTokens(ctx, consume, t)

	switch {
	case err == nil:
		return t.AccessID, refresh, t.AccessExpires, nil
	case errors.Is(err, errRefreshReused):
		r, _ := request.(*refreshRequest)
		if err := s.revokeReused(context.WithoutCancel(ctx), r.family, r.grant.ID); err != nil {
			return "", "", time.Time{}, err
		}

		return "", "", time.Time{}, oidc.ErrInvalidGrant().WithDescription("refresh token was already used")
	case errors.Is(err, errNotFound):
		return "", "", time.Time{}, oidc.ErrInvalidGrant().WithDescription("the code was already used or has expired")
	case errors.Is(err, errGrantInactive):
		return "", "", time.Time{}, oidc.ErrInvalidGrant().WithDescription("the connection was revoked or expired")
	default:
		return "", "", time.Time{}, err
	}
}

func (s *opStorage) revokeReused(ctx context.Context, family, grantID string) error {
	return errors.Join(s.store.revokeRefreshFamily(ctx, family), s.store.revokeGrantByID(ctx, grantID, "refresh_token_reuse"))
}

func (s *opStorage) TokenRequestByRefreshToken(ctx context.Context, refreshToken string) (op.RefreshTokenRequest, error) {
	rec, err := s.store.getRefreshToken(ctx, hashToken(refreshToken))
	if errors.Is(err, errNotFound) {
		return nil, oidc.ErrInvalidGrant().WithDescription("unknown refresh token")
	}

	if err != nil {
		return nil, err
	}

	if rec.Used {
		if err := s.revokeReused(ctx, rec.Family, rec.GrantID); err != nil {
			return nil, err
		}

		return nil, oidc.ErrInvalidGrant().WithDescription("refresh token was already used")
	}

	grant, err := s.store.getGrant(ctx, rec.GrantID)
	if err != nil && !errors.Is(err, errNotFound) {
		return nil, err
	}

	if err != nil || !grant.active(time.Now(), s.idleExpiry) {
		return nil, oidc.ErrInvalidGrant().WithDescription("the connection was revoked or expired")
	}

	return &refreshRequest{grant: grant, family: rec.Family, amr: rec.AMR, authTime: rec.AuthTime, scopes: slices.Clone(refreshScopes)}, nil
}

var refreshScopes = []string{oidc.ScopeOfflineAccess, pandaScope}

func (s *opStorage) TerminateSession(context.Context, string, string) error {
	return nil
}

func (s *opStorage) GetRefreshTokenInfo(ctx context.Context, _ string, token string) (string, string, error) {
	rec, err := s.store.getRefreshToken(ctx, hashToken(token))
	if errors.Is(err, errNotFound) {
		return "", "", op.ErrInvalidRefreshToken
	}

	if err != nil {
		return "", "", err
	}

	grant, err := s.store.getGrant(ctx, rec.GrantID)
	if errors.Is(err, errNotFound) {
		return "", "", op.ErrInvalidRefreshToken
	}

	if err != nil {
		return "", "", err
	}

	return grant.Principal, token, nil
}

func (s *opStorage) RevokeToken(ctx context.Context, tokenOrID, _, clientID string) *oidc.Error {
	rec, err := s.store.getRefreshToken(ctx, hashToken(tokenOrID))

	switch {
	case err == nil:
		return s.revokeGrantToken(ctx, rec.GrantID, clientID, func() error {
			if err := s.store.revokeRefreshFamily(ctx, rec.Family); err != nil {
				return err
			}

			return s.store.revokeGrantByID(ctx, rec.GrantID, "revoked_by_agent")
		})
	case !errors.Is(err, errNotFound):
		return oidc.ErrServerError().WithParent(err)
	}

	tokenID := tokenOrID
	if plain, err := s.crypto.Decrypt(tokenOrID); err == nil {
		tokenID, _, _ = strings.Cut(plain, ":")
	}

	access, err := s.store.accessToken(ctx, tokenID)
	if errors.Is(err, errNotFound) {
		return nil
	}

	if err != nil {
		return oidc.ErrServerError().WithParent(err)
	}

	return s.revokeGrantToken(ctx, access.GrantID, clientID, func() error {
		return s.store.deleteAccessToken(ctx, tokenID)
	})
}

func (s *opStorage) revokeGrantToken(ctx context.Context, grantID, clientID string, revoke func() error) *oidc.Error {
	grant, err := s.store.getGrant(ctx, grantID)
	if errors.Is(err, errNotFound) {
		return nil
	}

	if err != nil {
		return oidc.ErrServerError().WithParent(err)
	}

	if grant.ClientID != clientID {
		return oidc.ErrUnauthorizedClient().WithDescription("the token was not issued to this client")
	}

	if err := revoke(); err != nil {
		return oidc.ErrServerError().WithParent(err)
	}

	return nil
}

func (s *opStorage) SigningKey(context.Context) (op.SigningKey, error) {
	return s.key, nil
}

func (s *opStorage) SignatureAlgorithms(context.Context) ([]jose.SignatureAlgorithm, error) {
	return []jose.SignatureAlgorithm{jose.ES256}, nil
}

func (s *opStorage) KeySet(context.Context) ([]op.Key, error) {
	return []op.Key{publicKey{s.key}}, nil
}

func (s *opStorage) GetClientByClientID(ctx context.Context, clientID string) (op.Client, error) {
	rec, err := s.clients.resolve(ctx, clientID)
	if err != nil {
		return nil, err
	}

	return opClient{rec: rec}, nil
}

func (s *opStorage) AuthorizeClientIDSecret(ctx context.Context, clientID, secret string) error {
	rec, err := s.store.getClient(ctx, clientID)
	if err != nil || rec.SecretHash == nil || !constantTimeEqual(rec.SecretHash, hashToken(secret)) {
		return oidc.ErrInvalidClient()
	}

	return nil
}

func (s *opStorage) SetUserinfoFromScopes(context.Context, *oidc.UserInfo, string, string, []string) error {
	return nil
}

func (s *opStorage) SetUserinfoFromRequest(ctx context.Context, info *oidc.UserInfo, request op.IDTokenRequest, _ []string) error {
	grant, err := s.store.getGrant(ctx, request.GetSubject())
	if err != nil {
		return err
	}

	return s.setUserinfo(ctx, info, grant.Principal)
}

func (s *opStorage) SetUserinfoFromToken(ctx context.Context, info *oidc.UserInfo, tokenID, subject, _ string) error {
	access, err := s.store.accessToken(ctx, tokenID)
	if errors.Is(err, errNotFound) {
		return oidc.ErrAccessDenied().WithDescription("the access token is invalid or expired")
	}

	if err != nil {
		return err
	}

	grant, err := s.store.getGrant(ctx, access.GrantID)
	if err != nil && !errors.Is(err, errNotFound) {
		return err
	}

	if err != nil || grant.ID != subject || !grant.active(time.Now(), s.idleExpiry) {
		return oidc.ErrAccessDenied().WithDescription("the connection was revoked or expired")
	}

	return s.setUserinfo(ctx, info, grant.Principal)
}

func (s *opStorage) setUserinfo(ctx context.Context, info *oidc.UserInfo, principal string) error {
	u, err := s.store.getUser(ctx, principal)
	if err != nil {
		return err
	}

	info.Subject = u.Principal
	info.PreferredUsername = u.Username
	info.Name = u.Name

	return nil
}

func (s *opStorage) SetIntrospectionFromToken(context.Context, *oidc.IntrospectionResponse, string, string, string) error {
	return errors.New("token introspection is not supported")
}

func (s *opStorage) GetPrivateClaimsFromScopes(context.Context, string, string, []string) (map[string]any, error) {
	return nil, nil
}

func (s *opStorage) GetKeyByIDAndClientID(ctx context.Context, keyID, clientID string) (*jose.JSONWebKey, error) {
	rec, err := s.store.getClient(ctx, clientID)
	if err != nil || rec.JWKSURI == "" {
		return nil, errors.New("client has no keys")
	}

	return s.clients.clientKey(ctx, rec.JWKSURI, keyID)
}

func (s *opStorage) ValidateJWTProfileScopes(context.Context, string, []string) ([]string, error) {
	return nil, errors.New("not supported")
}

func (s *opStorage) Health(ctx context.Context) error {
	return s.store.db.Ping(ctx)
}

func (s *opStorage) StoreDeviceAuthorization(ctx context.Context, clientID, deviceCode, userCode string, expires time.Time, scopes []string) error {
	if clientID != deviceClientID {
		return oidc.ErrUnauthorizedClient().WithDescription("only the device client may use device login")
	}

	return s.store.putDevice(ctx, deviceRecord{
		DeviceHash:   deviceCodeHash(deviceCode),
		UserCodeHash: userCodeHash(userCode),
		WaitID:       randomToken(16),
		ClientID:     clientID,
		Scopes:       requestedStandardScopes(scopes),
		ExpiresAt:    expires,
	})
}

func (s *opStorage) GetDeviceAuthorizatonState(ctx context.Context, clientID, deviceCode string) (*op.DeviceAuthorizationState, error) {
	hash := deviceCodeHash(deviceCode)

	d, err := s.store.deviceByDeviceHash(ctx, hash)
	if errors.Is(err, errNotFound) || (err == nil && d.ClientID != clientID) {
		return nil, errors.New("unknown device code")
	}

	if err != nil {
		return nil, err
	}

	state := &op.DeviceAuthorizationState{ClientID: clientID, Expires: d.ExpiresAt, Denied: d.Denied}
	if !d.Decided || d.Denied || !time.Now().Before(d.ExpiresAt) {
		return state, nil
	}

	grant, err := s.store.getGrant(ctx, d.GrantID)
	if err != nil && !errors.Is(err, errNotFound) {
		return nil, err
	}

	if err != nil || !grant.active(time.Now(), s.idleExpiry) {
		state.Denied = true

		return state, nil
	}

	scratch := scratchFrom(ctx)
	if scratch == nil {
		return nil, errors.New("device token request without scratch space")
	}

	scratch.deviceHash = hash

	state.Done = true
	state.Subject = grant.ID
	state.Scopes = slices.Clone(d.Scopes)
	state.AMR = []string{"federated"}
	state.AuthTime = time.Now()

	return state, nil
}

func authCodeHash(code string) []byte   { return hashToken("code:" + code) }
func deviceCodeHash(code string) []byte { return hashToken("device:" + code) }
func userCodeHash(code string) []byte   { return hashToken("user:" + normalizeUserCode(code)) }
