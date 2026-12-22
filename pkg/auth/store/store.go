package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/auth/client"
)

const (
	credentialLockWait = 35 * time.Second

	credentialLockPoll = 50 * time.Millisecond
)

// ErrCredentialDowngrade is returned by Save when the new tokens cannot refresh
// (no refresh token) but the stored credential can. Replacing a refreshable
// credential with one that cannot refresh would silently downgrade a working
// session to one that dies at the next access-token expiry.
var ErrCredentialDowngrade = errors.New("refusing to overwrite a refreshable credential with one that cannot refresh")

var ErrCredentialBusy = errors.New("credentials are being refreshed by another process; retry shortly")

type Store interface {
	Path() string

	Save(tokens *client.Tokens) error

	Load() (*client.Tokens, error)

	Clear() error

	GetAccessToken() (string, error)

	Invalidate()

	IsAuthenticated() bool
}

type Config struct {
	// Path is the path to the credentials file.
	// Defaults to a namespaced file in ~/.config/panda/credentials/
	Path string

	IssuerURL string

	ClientID string

	Resource string

	RefreshBuffer time.Duration

	RefreshTokenTTL time.Duration

	// WriteLockWait bounds how long Save/Clear wait for the credentials file
	// lock before returning ErrCredentialBusy. Defaults to credentialLockWait.
	WriteLockWait time.Duration

	AuthClient client.Client
}

type store struct {
	log          logrus.FieldLogger
	cfg          Config
	mu           sync.RWMutex
	tokens       *client.Tokens
	forceRefresh bool
	refreshMu    sync.Mutex
}

func New(log logrus.FieldLogger, cfg Config) Store {
	if cfg.Path == "" {
		cfg.Path = defaultCredentialPath(cfg)
	}

	if cfg.RefreshBuffer == 0 {
		cfg.RefreshBuffer = 5 * time.Minute
	}

	if cfg.WriteLockWait == 0 {
		cfg.WriteLockWait = credentialLockWait
	}

	return &store{
		log: log.WithField("component", "credential-store"),
		cfg: cfg,
	}
}

func (s *store) Path() string {
	return s.cfg.Path
}

// Save persists tokens for login/logout-style writes. It serializes with
// concurrent refreshers in other processes via the credentials file lock and
// refuses to replace a refreshable credential with one that cannot refresh
// (ErrCredentialDowngrade), so an outdated login cannot silently downgrade a
// working session.
func (s *store) Save(tokens *client.Tokens) error {
	release, ok := s.lockForWrite()
	if !ok {
		return ErrCredentialBusy
	}
	defer release()

	if tokens.RefreshToken == "" {
		existing, err := s.Load()
		if err != nil {
			return fmt.Errorf("checking existing credential before overwrite: %w", err)
		}

		if existing != nil && existing.RefreshToken != "" {
			return ErrCredentialDowngrade
		}
	}

	return s.writeTokens(tokens)
}

func (s *store) lockForWrite() (release func(), ok bool) {
	deadline := time.Now().Add(s.cfg.WriteLockWait)

	for {
		releaseLock, acquired, err := tryFileLock(s.cfg.Path)
		if err != nil {
			s.log.WithError(err).Warn(
				"Credential file lock unavailable; writing without cross-process coordination",
			)

			return releaseLock, true
		}

		if acquired {
			return releaseLock, true
		}

		if time.Now().After(deadline) {
			return nil, false
		}

		time.Sleep(credentialLockPoll)
	}
}

func (s *store) writeTokens(tokens *client.Tokens) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Dir(s.cfg.Path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("creating config directory: %w", err)
	}

	data, err := json.MarshalIndent(tokens, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling tokens: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".credentials-*.tmp")
	if err != nil {
		return fmt.Errorf("creating temp credentials file: %w", err)
	}

	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()

		return fmt.Errorf("writing temp credentials file: %w", err)
	}

	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()

		return fmt.Errorf("setting credentials permissions: %w", err)
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()

		return fmt.Errorf("syncing temp credentials file: %w", err)
	}

	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing temp credentials file: %w", err)
	}

	if err := os.Rename(tmpName, s.cfg.Path); err != nil {
		return fmt.Errorf("replacing credentials file: %w", err)
	}

	s.tokens = tokens
	s.log.Debug("Saved credentials")

	return nil
}

func (s *store) Load() (*client.Tokens, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := os.Stat(s.cfg.Path); os.IsNotExist(err) {
		return nil, nil
	}

	data, err := os.ReadFile(s.cfg.Path)
	if err != nil {
		return nil, fmt.Errorf("reading credentials file: %w", err)
	}

	var tokens client.Tokens
	if err := json.Unmarshal(data, &tokens); err != nil {
		return nil, fmt.Errorf("unmarshaling tokens: %w", err)
	}

	s.tokens = &tokens

	return &tokens, nil
}

func (s *store) Clear() error {
	release, ok := s.lockForWrite()
	if !ok {
		return ErrCredentialBusy
	}
	defer release()

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.Remove(s.cfg.Path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("removing credentials file: %w", err)
	}

	s.tokens = nil
	s.log.Debug("Cleared credentials")

	return nil
}

func (s *store) GetAccessToken() (string, error) {
	tokens, err := s.getTokens()
	if err != nil {
		return "", fmt.Errorf("loading tokens: %w", err)
	}
	if tokens == nil {
		return "", fmt.Errorf("not authenticated")
	}

	if s.needsRefresh(tokens) {
		if tokens.RefreshToken == "" {
			if time.Now().Before(tokens.ExpiresAt) {
				return tokens.AccessToken, nil
			}

			return "", fmt.Errorf("access token expired and no refresh token available")
		}

		newTokens, err := s.refresh(tokens)
		if err != nil {
			if time.Now().Before(tokens.ExpiresAt) {
				return tokens.AccessToken, nil
			}

			return "", fmt.Errorf("refreshing token: %w", err)
		}
		tokens = newTokens
	}

	return tokens.AccessToken, nil
}

func (s *store) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.forceRefresh = true
}

func (s *store) forceRefreshRequested() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.forceRefresh
}

func (s *store) clearForceRefresh() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.forceRefresh = false
}

func (s *store) IsAuthenticated() bool {
	tokens, err := s.getTokens()
	if err != nil {
		return false
	}
	if tokens == nil {
		return false
	}

	return time.Now().Before(tokens.ExpiresAt)
}

func (s *store) getTokens() (*client.Tokens, error) {
	if tokens := s.snapshotTokens(); tokens != nil {
		return tokens, nil
	}

	return s.Load()
}

func (s *store) snapshotTokens() *client.Tokens {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.tokens
}

func (s *store) needsRefresh(tokens *client.Tokens) bool {
	if tokens == nil {
		return true
	}

	if s.forceRefreshRequested() {
		return true
	}

	if client.ShouldRefresh(
		time.Now(), tokens.ExpiresAt, tokens.ExpiresIn,
		s.cfg.RefreshBuffer, client.DefaultRefreshFraction,
	) {
		return true
	}

	if s.cfg.RefreshTokenTTL > 0 && !tokens.RefreshTokenIssuedAt.IsZero() {
		halfLife := tokens.RefreshTokenIssuedAt.Add(s.cfg.RefreshTokenTTL / 2)
		if time.Now().After(halfLife) {
			return true
		}
	}

	return false
}

func (s *store) refresh(prior *client.Tokens) (*client.Tokens, error) {
	if s.cfg.AuthClient == nil {
		return nil, fmt.Errorf("no auth client configured for refresh")
	}

	if prior == nil || prior.RefreshToken == "" {
		return nil, fmt.Errorf("no refresh token available")
	}

	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()

	if current := s.snapshotTokens(); current != nil && !s.needsRefresh(current) {
		return current, nil
	}

	release, acquired, lockErr := tryFileLock(s.cfg.Path)
	if lockErr != nil {
		s.log.WithError(lockErr).Warn(
			"Credential file lock unavailable; refreshing without cross-process coordination",
		)
	}

	if !acquired {
		s.log.Debug("Another process holds the credential lock; reusing its refreshed token")

		if reloaded, loadErr := s.Load(); loadErr == nil && reloaded != nil &&
			time.Now().Before(reloaded.ExpiresAt) {
			return reloaded, nil
		}

		if time.Now().Before(prior.ExpiresAt) {
			return prior, nil
		}

		return nil, fmt.Errorf("another process is refreshing credentials and the current token has expired")
	}
	defer release()

	if reloaded, loadErr := s.Load(); loadErr == nil && reloaded != nil && reloaded.RefreshToken != "" {
		if !s.needsRefresh(reloaded) {
			s.log.Debug("Credentials already refreshed by another process; reusing")

			return reloaded, nil
		}

		prior = reloaded
	}

	priorIssuedAt := prior.RefreshTokenIssuedAt

	s.log.WithField("expires_at", prior.ExpiresAt.Format(time.RFC3339)).Debug("Refreshing access token")

	newTokens, err := s.cfg.AuthClient.Refresh(context.Background(), prior.RefreshToken)
	if err != nil {
		if isInvalidGrant(err) {
			s.log.WithError(err).Warn(
				"Refresh token rejected (invalid_grant); it was rotated by another refresher " +
					"sharing these credentials, or revoked — dropping it; run `panda auth login`",
			)

			if dropErr := s.dropRefreshToken(prior.RefreshToken); dropErr != nil {
				s.log.WithError(dropErr).Warn("Failed to drop rejected refresh token")
			}
		} else {
			s.log.WithError(err).Warn("Failed to refresh access token")
		}

		return nil, fmt.Errorf("refreshing token: %w", err)
	}

	rotated := !newTokens.RefreshTokenIssuedAt.IsZero()
	if newTokens.RefreshTokenIssuedAt.IsZero() {
		newTokens.RefreshTokenIssuedAt = priorIssuedAt
	}

	if err := s.writeTokens(newTokens); err != nil {
		return nil, err
	}

	s.clearForceRefresh()

	s.log.WithFields(logrus.Fields{
		"rotated_refresh_token": rotated,
		"expires_at":            newTokens.ExpiresAt.Format(time.RFC3339),
	}).Info("Refreshed access token")

	return newTokens, nil
}

func (s *store) dropRefreshToken(rejected string) error {
	current, err := s.Load()
	if err != nil {
		return err
	}

	if current == nil || current.RefreshToken != rejected {
		return nil
	}

	current.RefreshToken = ""
	current.RefreshTokenIssuedAt = time.Time{}
	s.clearForceRefresh()

	return s.writeTokens(current)
}

func isInvalidGrant(err error) bool {
	return err != nil && strings.Contains(err.Error(), "invalid_grant")
}

func defaultCredentialPath(cfg Config) string {
	home, _ := os.UserHomeDir()
	newBaseDir := filepath.Join(home, ".config", "panda")
	oldBaseDir := filepath.Join(home, ".config", "ethpandaops-mcp")

	key := CredentialNamespaceKey(cfg.IssuerURL, cfg.ClientID, cfg.Resource)

	var newPath, oldPath string
	if key == "" {
		newPath = filepath.Join(newBaseDir, "credentials.json")
		oldPath = filepath.Join(oldBaseDir, "credentials.json")
	} else {
		newPath = filepath.Join(newBaseDir, "credentials", key+".json")
		oldPath = filepath.Join(oldBaseDir, "credentials", key+".json")
	}

	if _, err := os.Stat(newPath); os.IsNotExist(err) {
		if _, err := os.Stat(oldPath); err == nil {
			logrus.Warnf(
				"Using legacy credential path %s; move it to %s",
				oldPath, newPath,
			)

			return oldPath
		}
	}

	return newPath
}

func CredentialNamespaceKey(issuerURL, clientID, resource string) string {
	normalized := strings.Join([]string{
		strings.TrimSpace(strings.TrimRight(issuerURL, "/")),
		strings.TrimSpace(clientID),
		strings.TrimSpace(strings.TrimRight(resource, "/")),
	}, "\n")

	if strings.TrimSpace(strings.ReplaceAll(normalized, "\n", "")) == "" {
		return ""
	}

	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:8])
}
