package proxy

import "context"

// AuthUser represents the authenticated identity for proxy requests.
type AuthUser struct {
	Subject  string
	Username string
	Groups   []string
	// GitHubID and GitHubLogin are set when the token carries the verified
	// github_id and github_login claims.
	GitHubID    int64
	GitHubLogin string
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
