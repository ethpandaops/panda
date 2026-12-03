package proxy

import "context"

// AuthUser represents the authenticated identity for proxy requests.
type AuthUser struct {
	Issuer   string
	Subject  string
	Username string
	Groups   []string
	// PrincipalType ("user" or "service") and PrincipalID are the identity
	// the issuer asserted. When empty, the principal is Issuer and Subject.
	PrincipalType string
	PrincipalID   string
	// Delegation is set when an agent acts for the user. Its scopes cap
	// every authorization decision for the request.
	Delegation *Delegation
}

// Delegation describes an agent acting for a user: the agent's client, the
// grant the user approved, and the scopes they granted it.
type Delegation struct {
	Client string
	Grant  string
	Scopes []string
}

type authUserContextKey string

const proxyAuthUserKey authUserContextKey = "proxy_auth_user"

func withAuthUser(ctx context.Context, user *AuthUser) context.Context {
	return context.WithValue(ctx, proxyAuthUserKey, user)
}

// GetAuthUser returns the authenticated proxy user from the request context.
func GetAuthUser(ctx context.Context) *AuthUser {
	user, _ := ctx.Value(proxyAuthUserKey).(*AuthUser)
	return user
}
