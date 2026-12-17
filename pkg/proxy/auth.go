package proxy

import (
	"context"
	"net/http"
	"strings"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/auth"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

type AuthMode string

const (
	AuthModeNone AuthMode = "none"

	AuthModeOAuth AuthMode = "oauth"

	AuthModeOIDC AuthMode = "oidc"
)

type Authenticator interface {
	Middleware() func(http.Handler) http.Handler

	Start(ctx context.Context) error

	Stop() error
}

type noneAuthenticator struct {
	log logrus.FieldLogger
}

var (
	_ Authenticator = (*noneAuthenticator)(nil)
	_ Authenticator = (*authServerAuthenticator)(nil)
)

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
