package hosted

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
)

const (
	authRequestTTL = 10 * time.Minute
	deviceClientID = "panda-agent"
	consentPath    = "/consent/"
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
	Principal     string              `json:"principal,omitempty"`
	GrantID       string              `json:"grant_id,omitempty"`
	AuthTime      time.Time           `json:"auth_time"`
	Approved      bool                `json:"approved"`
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
func (r *authRequest) GetSubject() string                    { return r.Principal }
func (r *authRequest) Done() bool                            { return r.Approved }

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
func (r *refreshRequest) GetSubject() string          { return r.grant.Principal }
func (r *refreshRequest) SetCurrentScopes(s []string) { r.scopes = s }

type opClient struct {
	rec clientRecord
}

func (c opClient) GetID() string                    { return c.rec.ID }
func (c opClient) RedirectURIs() []string           { return c.rec.RedirectURIs }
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
	return []oidc.GrantType{oidc.GrantTypeCode, oidc.GrantTypeRefreshToken, oidc.GrantTypeDeviceCode}
}

func (c opClient) RestrictAdditionalIdTokenScopes() func([]string) []string {
	return func(scopes []string) []string { return scopes }
}

func (c opClient) RestrictAdditionalAccessTokenScopes() func([]string) []string {
	return func(scopes []string) []string { return scopes }
}

func (c opClient) IsScopeAllowed(scope string) bool {
	return strings.HasPrefix(scope, "panda:")
}

type opStorage struct {
	store      *store
	key        *signingKey
	clients    *clientResolver
	idleExpiry time.Duration
	tokenTTL   time.Duration

	mu           sync.Mutex
	deviceGrants map[*op.DeviceAuthorizationState]deviceGrant
}

type deviceGrant struct {
	grantID    string
	deviceCode string
}

var _ op.Storage = (*opStorage)(nil)

func (s *opStorage) CreateAuthRequest(ctx context.Context, req *oidc.AuthRequest, _ string) (op.AuthRequest, error) {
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
	}

	if req.CodeChallenge == "" {
		r.CodeChallenge = nil
	}

	return r, s.store.putAuthRequest(ctx, r)
}

func requestedStandardScopes(requested []string) []string {
	out := []string{oidc.ScopeOfflineAccess}
	if slices.Contains(requested, oidc.ScopeOpenID) {
		out = append(out, oidc.ScopeOpenID)
	}

	return out
}

func (s *opStorage) AuthRequestByID(ctx context.Context, id string) (op.AuthRequest, error) {
	return s.store.getAuthRequest(ctx, id)
}

func (s *opStorage) AuthRequestByCode(ctx context.Context, code string) (op.AuthRequest, error) {
	return s.store.authRequestByCode(ctx, code)
}

func (s *opStorage) SaveAuthCode(ctx context.Context, id, code string) error {
	return s.store.saveAuthCode(ctx, id, code)
}

func (s *opStorage) DeleteAuthRequest(ctx context.Context, id string) error {
	return s.store.deleteAuthRequest(ctx, id)
}

func (s *opStorage) grantFor(request op.TokenRequest) (string, error) {
	switch r := request.(type) {
	case *authRequest:
		return r.GrantID, nil
	case *refreshRequest:
		return r.grant.ID, nil
	case *op.DeviceAuthorizationState:
		s.mu.Lock()
		defer s.mu.Unlock()

		g, ok := s.deviceGrants[r]
		if !ok {
			return "", errors.New("device authorization has no grant")
		}

		delete(s.deviceGrants, r)

		return g.grantID, nil
	default:
		return "", fmt.Errorf("unsupported token request %T", request)
	}
}

func (s *opStorage) CreateAccessToken(ctx context.Context, request op.TokenRequest) (string, time.Time, error) {
	grantID, err := s.grantFor(request)
	if err != nil {
		return "", time.Time{}, err
	}

	return s.newAccessToken(ctx, grantID)
}

func (s *opStorage) newAccessToken(ctx context.Context, grantID string) (string, time.Time, error) {
	if grantID == "" {
		return "", time.Time{}, oidc.ErrAccessDenied().WithDescription("the request was not approved")
	}

	id := randomToken(18)
	expires := time.Now().Add(s.tokenTTL)

	return id, expires, s.store.putAccessToken(ctx, id, grantID, expires)
}

func (s *opStorage) CreateAccessAndRefreshTokens(ctx context.Context, request op.TokenRequest, currentRefreshToken string) (string, string, time.Time, error) {
	var (
		grantID  string
		family   string
		amr      []string
		authTime time.Time
	)

	switch r := request.(type) {
	case *refreshRequest:
		reused, err := s.store.markRefreshUsed(ctx, hashToken(currentRefreshToken))
		if err != nil {
			return "", "", time.Time{}, err
		}

		if reused {
			_ = s.store.revokeRefreshFamily(ctx, r.family)
			_ = s.store.revokeGrantByID(ctx, r.grant.ID, "refresh_token_reuse")

			return "", "", time.Time{}, oidc.ErrInvalidGrant().WithDescription("refresh token was already used")
		}

		grantID, family, amr, authTime = r.grant.ID, r.family, r.amr, r.authTime
	default:
		id, err := s.grantFor(request)
		if err != nil {
			return "", "", time.Time{}, err
		}

		if d, ok := request.(*op.DeviceAuthorizationState); ok {
			amr, authTime = d.AMR, d.AuthTime
		} else if a, ok := request.(*authRequest); ok {
			amr, authTime = a.GetAMR(), a.AuthTime
		}

		grantID, family = id, randomToken(12)
	}

	accessID, expires, err := s.newAccessToken(ctx, grantID)
	if err != nil {
		return "", "", time.Time{}, err
	}

	refresh := randomToken(32)
	if err := s.store.putRefreshToken(ctx, hashToken(refresh), refreshRecord{GrantID: grantID, Family: family, AMR: amr, AuthTime: authTime}); err != nil {
		return "", "", time.Time{}, err
	}

	return accessID, refresh, expires, nil
}

func (s *opStorage) TokenRequestByRefreshToken(ctx context.Context, refreshToken string) (op.RefreshTokenRequest, error) {
	rec, err := s.store.getRefreshToken(ctx, hashToken(refreshToken))
	if err != nil {
		return nil, oidc.ErrInvalidGrant().WithDescription("unknown refresh token")
	}

	if rec.Used {
		_ = s.store.revokeRefreshFamily(ctx, rec.Family)
		_ = s.store.revokeGrantByID(ctx, rec.GrantID, "refresh_token_reuse")

		return nil, oidc.ErrInvalidGrant().WithDescription("refresh token was already used")
	}

	grant, err := s.store.getGrant(ctx, rec.GrantID)
	if err != nil || !grant.active(time.Now(), s.idleExpiry) {
		return nil, oidc.ErrInvalidGrant().WithDescription("the connection was revoked or expired")
	}

	return &refreshRequest{grant: grant, family: rec.Family, amr: rec.AMR, authTime: rec.AuthTime, scopes: tokenScopes(grant.Scopes)}, nil
}

func tokenScopes(granted []string) []string {
	return append([]string{oidc.ScopeOfflineAccess}, granted...)
}

func (s *opStorage) TerminateSession(context.Context, string, string) error {
	return nil
}

func (s *opStorage) GetRefreshTokenInfo(ctx context.Context, _ string, token string) (string, string, error) {
	rec, err := s.store.getRefreshToken(ctx, hashToken(token))
	if err != nil {
		return "", "", op.ErrInvalidRefreshToken
	}

	grant, err := s.store.getGrant(ctx, rec.GrantID)
	if err != nil {
		return "", "", op.ErrInvalidRefreshToken
	}

	return grant.Principal, token, nil
}

func (s *opStorage) RevokeToken(ctx context.Context, tokenOrID, _, _ string) *oidc.Error {
	if rec, err := s.store.getRefreshToken(ctx, hashToken(tokenOrID)); err == nil {
		_ = s.store.revokeRefreshFamily(ctx, rec.Family)
		_ = s.store.revokeGrantByID(ctx, rec.GrantID, "revoked_by_agent")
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
	return s.setUserinfo(ctx, info, request.GetSubject())
}

func (s *opStorage) SetUserinfoFromToken(ctx context.Context, info *oidc.UserInfo, _, subject, _ string) error {
	return s.setUserinfo(ctx, info, subject)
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

func (s *opStorage) SetIntrospectionFromToken(ctx context.Context, resp *oidc.IntrospectionResponse, _, subject, clientID string) error {
	resp.Active = true
	resp.Subject = subject
	resp.ClientID = clientID

	return nil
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
	return s.store.putDevice(ctx, deviceRecord{
		DeviceCode: deviceCode,
		UserCode:   userCode,
		ClientID:   clientID,
		Scopes:     requestedStandardScopes(scopes),
		ExpiresAt:  expires,
	})
}

func (s *opStorage) GetDeviceAuthorizatonState(ctx context.Context, clientID, deviceCode string) (*op.DeviceAuthorizationState, error) {
	d, err := s.store.deviceByDeviceCode(ctx, deviceCode)
	if err != nil || d.ClientID != clientID {
		return nil, errors.New("unknown device code")
	}

	state := &op.DeviceAuthorizationState{ClientID: clientID, Expires: d.ExpiresAt, Denied: d.Denied}
	if !d.Decided || d.Denied {
		return state, nil
	}

	grant, err := s.store.getGrant(ctx, d.GrantID)
	if err != nil || !grant.active(time.Now(), s.idleExpiry) {
		state.Denied = true

		return state, nil
	}

	if err := s.store.consumeDevice(ctx, deviceCode); err != nil {
		return nil, err
	}

	state.Done = true
	state.Subject = grant.Principal
	state.Scopes = tokenScopes(grant.Scopes)
	state.AMR = []string{"federated"}
	state.AuthTime = time.Now()

	s.mu.Lock()
	s.deviceGrants[state] = deviceGrant{grantID: grant.ID, deviceCode: deviceCode}
	s.mu.Unlock()

	return state, nil
}
