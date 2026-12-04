package proxy

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/golang-jwt/jwt/v5"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/internal/version"
)

// OIDCIssuerConfig identifies a trusted OIDC issuer and the audience (client ID)
// expected in the tokens it issues.
type OIDCIssuerConfig struct {
	IssuerURL string `yaml:"issuer_url"`
	ClientID  string `yaml:"client_id"`
	// PrincipalClaims sets whether this issuer asserts identities with the
	// principal_type ("user" or "service") and principal_id claims, which
	// become the authorization principal. "" ignores them, so the principal
	// is the issuer-qualified subject. "optional" uses them when present and
	// falls back to the subject. "required" rejects tokens without them.
	PrincipalClaims string `yaml:"principal_claims,omitempty"`
	// Delegation, when set, makes this issuer and client an agent-delegation
	// profile: its tokens are accepted only together with a delegation
	// assertion in the X-Panda-Delegation header, and the assertion's
	// permissions cap what the request may do.
	Delegation *DelegationConfig `yaml:"delegation,omitempty"`
}

// DelegationConfig identifies the service that signs delegation assertions.
type DelegationConfig struct {
	// Issuer is the iss the assertions must carry.
	Issuer string `yaml:"issuer"`
	// JWKSURL serves the keys that sign the assertions.
	JWKSURL string `yaml:"jwks_url"`
	// Audience is the aud the assertions must carry.
	Audience string `yaml:"audience"`
}

// Values of OIDCIssuerConfig.PrincipalClaims.
const (
	PrincipalClaimsOptional = "optional"
	PrincipalClaimsRequired = "required"
)

// Values of the principal_type claim.
const (
	PrincipalTypeUser    = "user"
	PrincipalTypeService = "service"
)

// OIDCAuthenticatorConfig configures the external OIDC authenticator. A token is
// accepted if it verifies against ANY configured issuer, which lets the proxy
// trust (for example) humans on one IdP and machine identities on another
// simultaneously. At least one issuer is required.
type OIDCAuthenticatorConfig struct {
	Issuers []OIDCIssuerConfig
}

type oidcIssuer struct {
	issuerURL       string
	clientID        string
	principalClaims string
	delegation      *DelegationConfig
}

type oidcVerifier struct {
	verifier        *oidc.IDTokenVerifier
	clientID        string
	principalClaims string
	delegation      *delegationVerifier
}

type oidcAuthenticator struct {
	log        logrus.FieldLogger
	issuers    []oidcIssuer
	httpClient *http.Client

	mu        sync.RWMutex
	verifiers map[string][]oidcVerifier
}

type oidcTokenClaims struct {
	Subject           string   `json:"sub"`
	PreferredUsername string   `json:"preferred_username"`
	Email             string   `json:"email"`
	Name              string   `json:"name"`
	Groups            []string `json:"groups"`
	Orgs              []string `json:"orgs"`
	PrincipalType     string   `json:"principal_type"`
	PrincipalID       string   `json:"principal_id"`
}

var _ Authenticator = (*oidcAuthenticator)(nil)

func NewOIDCAuthenticator(log logrus.FieldLogger, cfg OIDCAuthenticatorConfig) (Authenticator, error) {
	if len(cfg.Issuers) == 0 {
		return nil, fmt.Errorf("at least one issuer is required")
	}

	issuers := make([]oidcIssuer, 0, len(cfg.Issuers))
	profiles := make(map[[2]string]struct{}, len(cfg.Issuers))
	for i, candidate := range cfg.Issuers {
		// Pass the issuer through as-is (no trailing-slash trimming): go-oidc
		// requires the configured issuer to match the IdP's advertised issuer
		// exactly, and some IdPs advertise a path with a trailing slash (e.g.
		// Authentik's ".../application/o/<app>/").
		issuerURL := strings.TrimSpace(candidate.IssuerURL)
		clientID := strings.TrimSpace(candidate.ClientID)
		if issuerURL == "" {
			return nil, fmt.Errorf("issuer URL is required (issuer index %d)", i)
		}
		if clientID == "" {
			return nil, fmt.Errorf("client ID is required for issuer %q", issuerURL)
		}
		if _, duplicate := profiles[[2]string{issuerURL, clientID}]; duplicate {
			return nil, fmt.Errorf("issuer %q with client ID %q is configured more than once", issuerURL, clientID)
		}
		profiles[[2]string{issuerURL, clientID}] = struct{}{}
		switch candidate.PrincipalClaims {
		case "", PrincipalClaimsOptional, PrincipalClaimsRequired:
		default:
			return nil, fmt.Errorf("principal_claims for issuer %q must be empty, %q or %q",
				issuerURL, PrincipalClaimsOptional, PrincipalClaimsRequired)
		}
		if d := candidate.Delegation; d != nil && (d.Issuer == "" || d.JWKSURL == "" || d.Audience == "") {
			return nil, fmt.Errorf("delegation for issuer %q needs issuer, jwks_url and audience", issuerURL)
		}

		issuers = append(issuers, oidcIssuer{
			issuerURL:       issuerURL,
			clientID:        clientID,
			principalClaims: candidate.PrincipalClaims,
			delegation:      candidate.Delegation,
		})
	}

	return &oidcAuthenticator{
		log: log.WithFields(logrus.Fields{
			"auth_mode": AuthModeOIDC,
			"issuers":   issuerURLs(issuers),
		}),
		issuers: issuers,
		httpClient: &http.Client{
			Transport: &version.Transport{},
			Timeout:   15 * time.Second,
		},
	}, nil
}

func (a *oidcAuthenticator) Start(ctx context.Context) error {
	ctx = oidc.ClientContext(ctx, a.httpClient)

	// Entries may share an issuer URL with different client IDs. Discover each
	// issuer once so its verifiers share one cached JWKS.
	providers := make(map[string]*oidc.Provider, len(a.issuers))
	verifiers := make(map[string][]oidcVerifier, len(a.issuers))
	for _, issuer := range a.issuers {
		provider, ok := providers[issuer.issuerURL]
		if !ok {
			// NewProvider fails unless the advertised issuer equals issuerURL, so
			// it is the exact value a token's iss claim must carry.
			var err error
			provider, err = oidc.NewProvider(ctx, issuer.issuerURL)
			if err != nil {
				return fmt.Errorf("discovering OIDC provider %q: %w", issuer.issuerURL, err)
			}
			providers[issuer.issuerURL] = provider
		}

		verifier := oidcVerifier{
			verifier:        provider.Verifier(&oidc.Config{ClientID: issuer.clientID}),
			clientID:        issuer.clientID,
			principalClaims: issuer.principalClaims,
		}

		if issuer.delegation != nil {
			verifier.delegation = newDelegationVerifier(ctx, *issuer.delegation)
		}

		verifiers[issuer.issuerURL] = append(verifiers[issuer.issuerURL], verifier)
	}

	a.mu.Lock()
	a.verifiers = verifiers
	a.mu.Unlock()

	a.log.WithField("issuer_count", len(verifiers)).Info("External OIDC authenticator initialized")

	return nil
}

func (a *oidcAuthenticator) Stop() error {
	return nil
}

func (a *oidcAuthenticator) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
			if !strings.HasPrefix(authHeader, "Bearer ") {
				writeBearerError(w, http.StatusUnauthorized, "missing or invalid Authorization header")
				return
			}

			rawToken := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
			if rawToken == "" {
				writeBearerError(w, http.StatusUnauthorized, "missing bearer token")
				return
			}

			a.mu.RLock()
			verifiers := a.verifiers
			a.mu.RUnlock()
			if len(verifiers) == 0 {
				http.Error(w, "authenticator not initialized", http.StatusServiceUnavailable)
				return
			}

			// Route by the unverified iss claim, then fully verify against that
			// issuer only. go-oidc checks the signature before the issuer and
			// refetches JWKS on every unknown kid, so trying each issuer in turn
			// costs a JWKS fetch from the wrong IdP per request.
			var unverified jwt.RegisteredClaims
			if _, _, err := jwt.NewParser().ParseUnverified(rawToken, &unverified); err != nil {
				writeBearerError(w, http.StatusUnauthorized, "malformed token")
				return
			}

			issuerVerifiers, ok := verifiers[unverified.Issuer]
			if !ok {
				a.log.WithField("iss", unverified.Issuer).Debug("OIDC token from untrusted issuer")
				writeBearerError(w, http.StatusUnauthorized, "untrusted token issuer")
				return
			}

			// Same-issuer verifiers share one key set, so trying each client ID
			// costs no extra JWKS fetch.
			verifyCtx := oidc.ClientContext(r.Context(), a.httpClient)
			var token *oidc.IDToken
			var verifyErr error
			var match *oidcVerifier
			for i := range issuerVerifiers {
				candidate := &issuerVerifiers[i]

				verified, err := candidate.verifier.Verify(verifyCtx, rawToken)
				if err == nil {
					err = checkIssuingClient(verified, candidate.clientID)
				}
				if err != nil {
					verifyErr = err
					continue
				}

				if match != nil && !match.sameProfile(candidate) {
					a.log.WithField("client_ids", []string{match.clientID, candidate.clientID}).
						Debug("OIDC token matches more than one client profile")
					writeBearerError(w, http.StatusUnauthorized, "token audience matches more than one client")
					return
				}

				match, token = candidate, verified
			}
			if match == nil {
				a.log.WithError(verifyErr).Debug("OIDC token verification failed")
				writeBearerError(w, http.StatusUnauthorized, "invalid token")
				return
			}

			principalClaims := match.principalClaims
			delegation := match.delegation

			var claims oidcTokenClaims
			if err := token.Claims(&claims); err != nil {
				a.log.WithError(err).Debug("OIDC claims decoding failed")
				writeBearerError(w, http.StatusUnauthorized, "invalid token claims")
				return
			}

			subject := claims.Subject
			if subject == "" {
				subject = token.Subject
			}
			if subject == "" {
				writeBearerError(w, http.StatusUnauthorized, "token subject is missing")
				return
			}

			groups := append([]string(nil), claims.Groups...)
			if len(groups) == 0 {
				groups = append(groups, claims.Orgs...)
			}

			username := firstNonEmpty(claims.PreferredUsername, claims.Email, claims.Name, subject)

			user := &AuthUser{
				Issuer:   token.Issuer,
				Subject:  subject,
				Username: username,
				Groups:   groups,
			}

			if principalClaims != "" {
				switch {
				case claims.PrincipalType == "" && claims.PrincipalID == "" && principalClaims == PrincipalClaimsOptional:
				case (claims.PrincipalType == PrincipalTypeUser || claims.PrincipalType == PrincipalTypeService) && claims.PrincipalID != "":
					user.PrincipalType = claims.PrincipalType
					user.PrincipalID = claims.PrincipalID
				default:
					writeBearerError(w, http.StatusUnauthorized, "token has no valid principal_type and principal_id")
					return
				}
			}

			if delegation != nil {
				assertion := strings.TrimSpace(r.Header.Get(DelegationHeader))
				if assertion == "" {
					writeBearerError(w, http.StatusUnauthorized, "delegation assertion is required for this client")
					return
				}

				granted, err := delegation.verify(verifyCtx, assertion, rawToken, subject)
				if err != nil {
					a.log.WithError(err).Debug("Delegation assertion rejected")
					writeBearerError(w, http.StatusUnauthorized, "invalid delegation assertion")
					return
				}

				user.Delegation = granted
			}

			ctx := withAuthUser(r.Context(), user)

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func (v *oidcVerifier) sameProfile(other *oidcVerifier) bool {
	if v.principalClaims != other.principalClaims || (v.delegation == nil) != (other.delegation == nil) {
		return false
	}

	return v.delegation == nil || v.delegation.cfg == other.delegation.cfg
}

// OpenID Connect Core 3.1.3.7 (azp) and RFC 9068 (client_id).
func checkIssuingClient(token *oidc.IDToken, clientID string) error {
	var claims struct {
		AuthorizedParty *string `json:"azp"`
		ClientID        *string `json:"client_id"`
	}
	if err := token.Claims(&claims); err != nil {
		return fmt.Errorf("decoding client claims: %w", err)
	}

	if claims.AuthorizedParty != nil && *claims.AuthorizedParty != clientID {
		return fmt.Errorf("token was issued to client %q, not %q", *claims.AuthorizedParty, clientID)
	}

	if claims.ClientID != nil && *claims.ClientID != clientID {
		return fmt.Errorf("token was issued to client %q, not %q", *claims.ClientID, clientID)
	}

	return nil
}

func issuerURLs(issuers []oidcIssuer) []string {
	urls := make([]string, 0, len(issuers))
	for _, issuer := range issuers {
		urls = append(urls, issuer.issuerURL)
	}

	return urls
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}

	return ""
}

func writeBearerError(w http.ResponseWriter, status int, description string) {
	w.Header().Set("WWW-Authenticate",
		fmt.Sprintf(`Bearer error="invalid_token", error_description="%s"`, description))
	http.Error(w, description, status)
}
