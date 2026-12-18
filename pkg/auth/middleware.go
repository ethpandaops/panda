package auth

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/golang-jwt/jwt/v5"
)

type AuthUser struct {
	Subject     string
	Username    string
	Groups      []string
	GitHubLogin string
	GitHubID    int64
	Orgs        []string
}

type authUserKeyType string

const authUserKey authUserKeyType = "auth_user"

func GetAuthUser(ctx context.Context) *AuthUser {
	user, _ := ctx.Value(authUserKey).(*AuthUser)
	return user
}

func (s *authorizationServer) Middleware() func(http.Handler) http.Handler {
	if !s.cfg.Enabled {
		return func(next http.Handler) http.Handler { return next }
	}

	publicPaths := map[string]bool{
		"/":                                     true,
		"/health":                               true,
		"/ready":                                true,
		"/.well-known/oauth-protected-resource": true,
		"/.well-known/oauth-authorization-server": true,
	}

	publicPrefixes := []string{"/auth/", "/.well-known/"}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if publicPaths[r.URL.Path] {
				next.ServeHTTP(w, r)
				return
			}
			for _, prefix := range publicPrefixes {
				if strings.HasPrefix(r.URL.Path, prefix) {
					next.ServeHTTP(w, r)
					return
				}
			}

			authHeader := r.Header.Get("Authorization")
			if !strings.HasPrefix(authHeader, "Bearer ") {
				baseURL := s.issuerURL
				s.writeUnauthorized(w, baseURL, "missing or invalid Authorization header")
				return
			}

			tokenStr := strings.TrimPrefix(authHeader, "Bearer ")
			baseURL := s.issuerURL

			claims := &tokenClaims{}
			token, err := jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (any, error) {
				if t.Method.Alg() != jwt.SigningMethodHS256.Alg() {
					return nil, fmt.Errorf("unexpected signing method")
				}
				return s.secretKey, nil
			}, jwt.WithIssuer(baseURL), jwt.WithExpirationRequired())

			if err != nil || !token.Valid {
				s.writeUnauthorized(w, baseURL, "invalid token")
				return
			}

			audienceValid := false
			for _, aud := range claims.Audience {
				if aud == baseURL {
					audienceValid = true
					break
				}
			}
			if !audienceValid {
				s.writeUnauthorized(w, baseURL, "token audience mismatch")
				return
			}

			ctx := context.WithValue(r.Context(), authUserKey, &AuthUser{
				Subject:     claims.Subject,
				Username:    claims.GitHubLogin,
				Groups:      append([]string(nil), claims.Orgs...),
				GitHubLogin: claims.GitHubLogin,
				GitHubID:    claims.GitHubID,
				Orgs:        claims.Orgs,
			})

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
