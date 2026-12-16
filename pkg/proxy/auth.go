package proxy

import (
	"context"
	"net/http"
	"strings"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/auth"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

// AuthMode determines how the proxy authenticates requests.
type AuthMode string

const (
	// AuthModeNone disables authentication (for local development only).
	AuthModeNone AuthMode = "none"

	// AuthModeOAuth enables the embedded GitHub-backed OAuth server on the proxy control plane
	// and validates proxy-issued bearer tokens on data-plane routes.
	AuthModeOAuth AuthMode = "oauth"

	// AuthModeOIDC validates bearer tokens from an external OpenID Connect issuer.
	AuthModeOIDC AuthMode = "oidc"
)

// Authenticator validates incoming requests to the proxy.
type Authenticator interface {
	// Middleware returns an HTTP middleware that authenticates requests.
	Middleware() func(http.Handler) http.Handler

	// Start starts any background processes.
	Start(ctx context.Context) error

	// Stop stops any background processes.
	Stop() error
}

// noneAuthenticator allows all requests without authentication.
// This is for local development only.
type noneAuthenticator struct {
	log logrus.FieldLogger
}

// Compile-time interface checks.
var (
	_ Authenticator = (*noneAuthenticator)(nil)
	_ Authenticator = (*authServerAuthenticator)(nil)
)

// NewNoneAuthenticator creates an authenticator that allows all requests.
func NewNoneAuthenticator(log logrus.FieldLogger) Authenticator {
	return &noneAuthenticator{
		log: log.WithField("auth_mode", AuthModeNone),
	}
}

func (a *noneAuthenticator) Start(_ context.Context) error {
	a.log.Warn("Authentication is DISABLED - this should only be used for local development")

	return nil
}

func (a *noneAuthenticator) Stop() error {
	return nil
}

func (a *noneAuthenticator) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r)
		})
	}
}

type authServerAuthenticator struct {
	svc auth.AuthorizationServer
}

func NewAuthServerAuthenticator(svc auth.AuthorizationServer) Authenticator {
	return &authServerAuthenticator{svc: svc}
}

func (a *authServerAuthenticator) Start(ctx context.Context) error {
	return a.svc.Start(ctx)
}

func (a *authServerAuthenticator) Stop() error {
	return a.svc.Stop()
}

func (a *authServerAuthenticator) Middleware() func(http.Handler) http.Handler {
	return a.svc.Middleware()
}

func stripCallerCredentials(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		// The devnet relay acts as the caller: it exchanges the caller's own
		// verified token at the IdP. It never forwards it upstream.
		if strings.HasPrefix(r.URL.Path, "/devnet/") {
			if token := handlers.CallerTokenFromHeader(r.Header.Get("Authorization")); token != "" {
				ctx = handlers.WithCallerToken(ctx, token)
			}
		}

		r = r.Clone(ctx)
		r.Header.Del("Authorization")
		r.Header.Del(DelegationHeader)

		next.ServeHTTP(w, r)
	})
}

// GetUserID extracts the authenticated user ID from the request context.
func GetUserID(ctx context.Context) string {
	user := GetAuthUser(ctx)
	if user != nil && user.Subject != "" {
		return user.Subject
	}

	legacyUser := auth.GetAuthUser(ctx)
	if legacyUser == nil || legacyUser.Subject == "" {
		return ""
	}

	return legacyUser.Subject
}
