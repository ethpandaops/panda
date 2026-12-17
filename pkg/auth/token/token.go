package token

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/auth/client"
	"github.com/ethpandaops/panda/pkg/auth/store"
)

const ModeClientCredentials = "client_credentials"

var ErrNotAuthenticated = errors.New("not authenticated")

const clientCredentialsBuffer = 5 * time.Minute

// Config describes how to build a Source. A blank IssuerURL or ClientID means
// no auth is configured and NewSource returns nil.
type Config struct {
	IssuerURL       string
	ClientID        string
	Resource        string
	Username        string
	Password        string
	Mode            string
	RefreshTokenTTL time.Duration
	MintTimeout     time.Duration
}

type Source interface {
	Token(ctx context.Context) (string, error)

	// Invalidate drops any cached access token so the next Token call obtains a
	// fresh one. Used when the proxy rejects a token that has not yet hit the
	// local expiry buffer (e.g. server-side revocation).
	Invalidate()
}

type refreshSource struct {
	store store.Store
}

type clientCredentialsSource struct {
	log         logrus.FieldLogger
	client      client.Client
	mintTimeout time.Duration

	mu     sync.Mutex
	tokens *client.Tokens
}

// NewSource builds the access-token Source for cfg, owning the grant decision
// and the construction of the OAuth client and (for interactive grants) the
// on-disk credential store. It returns nil when no auth is configured, so the
// proxy can treat "no token source" as "no auth required".
func NewSource(log logrus.FieldLogger, cfg Config) Source {
	issuer := strings.TrimRight(cfg.IssuerURL, "/")
	clientID := strings.TrimSpace(cfg.ClientID)

	if issuer == "" || clientID == "" {
		return nil
	}

	resource := strings.TrimRight(cfg.Resource, "/")

	authClient := client.New(log, client.Config{
		IssuerURL: issuer,
		ClientID:  clientID,
		Resource:  resource,
		Username:  cfg.Username,
		Password:  cfg.Password,
	})

	if cfg.Mode == ModeClientCredentials {
		return NewClientCredentialsSource(log, authClient, cfg.MintTimeout)
	}

	return NewRefreshSource(store.New(log, store.Config{
		AuthClient:      authClient,
		IssuerURL:       issuer,
		ClientID:        clientID,
		Resource:        resource,
		RefreshTokenTTL: cfg.RefreshTokenTTL,
	}))
}

func NewRefreshSource(s store.Store) Source {
	return &refreshSource{store: s}
}

func NewClientCredentialsSource(log logrus.FieldLogger, c client.Client, mintTimeout time.Duration) Source {
	return &clientCredentialsSource{
		log:         log.WithField("component", "client-credentials-token"),
		client:      c,
		mintTimeout: mintTimeout,
	}
}

func (s *refreshSource) Token(_ context.Context) (string, error) {
	tokens, err := s.store.Load()
	if err != nil {
		return "", err
	}

	if tokens == nil {
		return "", ErrNotAuthenticated
	}

	return s.store.GetAccessToken()
}

func (s *refreshSource) Invalidate() {
	s.store.Invalidate()
}

func (s *clientCredentialsSource) Token(_ context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.tokens != nil && !client.ShouldRefresh(
		time.Now(), s.tokens.ExpiresAt, s.tokens.ExpiresIn,
		clientCredentialsBuffer, client.DefaultRefreshFraction,
	) {
		return s.tokens.AccessToken, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), s.mintTimeout)
	defer cancel()

	tokens, err := s.client.ClientCredentials(ctx)
	if err != nil {
		if s.tokens != nil && time.Now().Before(s.tokens.ExpiresAt) {
			s.log.WithError(err).Warn("Re-minting client_credentials token failed; using cached token")

			return s.tokens.AccessToken, nil
		}

		return "", fmt.Errorf("minting client_credentials token: %w", err)
	}

	s.tokens = tokens

	return tokens.AccessToken, nil
}

func (s *clientCredentialsSource) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.tokens = nil
}
