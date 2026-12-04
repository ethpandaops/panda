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
	// Delegation is set when an agent acts for the user. Its permissions
	// cap every authorization decision for the request.
	Delegation *Delegation
}

// Delegation describes an agent acting for a user: the agent's client, the
// grant the user approved, and the permissions they granted it.
type Delegation struct {
	Client      string
	Grant       string
	Permissions DelegatedPermissions
}

// DelegatedPermissions is what a person granted an agent. It can only narrow
// the person's own access: each entry still needs a policy that permits the
// person. Entries that name nothing the proxy knows grant nothing.
type DelegatedPermissions struct {
	// AllData grants query on every datasource and read-only ethnode requests.
	AllData bool `json:"all_data,omitempty"`
	// Datasources are "<type>/<name>" ids, e.g. "clickhouse/xatu", matching
	// the Datasource entities policies name. A datasource covers its variants.
	Datasources []string `json:"datasources,omitempty"`
	// Workflows are github.workflows ids, granting read and dispatch.
	Workflows []string `json:"workflows,omitempty"`
	// Features are FeatureEthNode (read-only node requests), FeatureFaucet
	// and FeatureUploads.
	Features []string `json:"features,omitempty"`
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
