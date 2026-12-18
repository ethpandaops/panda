package proxy

import "context"

type AuthUser struct {
	Issuer   string
	Subject  string
	Username string
	Groups   []string
	// PrincipalType ("user" or "service") and PrincipalID are the identity
	// the issuer asserted. When empty, the principal is Issuer and Subject.
	PrincipalType string
	PrincipalID   string
	Delegation    *Delegation
}

type Delegation struct {
	Client      string
	Grant       string
	Permissions DelegatedPermissions
}

type DelegatedPermissions struct {
	AllData     bool     `json:"all_data,omitempty"`
	Datasources []string `json:"datasources,omitempty"`
	Workflows   []string `json:"workflows,omitempty"`
	Features    []string `json:"features,omitempty"`
}

type authUserContextKey string

const proxyAuthUserKey authUserContextKey = "proxy_auth_user"

func withAuthUser(ctx context.Context, user *AuthUser) context.Context {
	return context.WithValue(ctx, proxyAuthUserKey, user)
}

func GetAuthUser(ctx context.Context) *AuthUser {
	user, _ := ctx.Value(proxyAuthUserKey).(*AuthUser)
	return user
}
