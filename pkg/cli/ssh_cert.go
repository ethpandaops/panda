package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ethpandaops/panda/pkg/access"
)

const (
	sshPeopleLifetime   = time.Hour
	sshAgentLifetime    = 5 * time.Minute
	sshCertMinRemaining = time.Minute
	sshCATimeout        = 30 * time.Second
)

// sshCerts names certificates USER@HOST-cert.pub so that ssh's
// CertificateFile %r@%h-cert.pub finds them.
type sshCerts struct {
	dir string
}

func sshCertDir(caURL string) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("finding cache directory: %w", err)
	}

	sum := sha256.Sum256([]byte(strings.TrimRight(caURL, "/")))

	return filepath.Join(cache, "panda", "ssh", hex.EncodeToString(sum[:8])), nil
}

func openSSHCerts(caURL string) (*sshCerts, error) {
	dir, err := sshCertDir(caURL)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating %s: %w", dir, err)
	}

	return &sshCerts{dir: dir}, nil
}

func (c *sshCerts) keyPath() string {
	return filepath.Join(c.dir, "id_ed25519")
}

func (c *sshCerts) certPath(principal string) string {
	return filepath.Join(c.dir, principal+"-cert.pub")
}

// key links a new key into place so that, when ssh starts hooks for several
// hosts at once, they all end up with the first one.
func (c *sshCerts) key() (ssh.Signer, error) {
	data, err := os.ReadFile(c.keyPath())
	if errors.Is(err, fs.ErrNotExist) {
		err = c.createKey()
		if err == nil {
			data, err = os.ReadFile(c.keyPath())
		}
	}

	if err != nil {
		return nil, fmt.Errorf("reading SSH key: %w", err)
	}

	return ssh.ParsePrivateKey(data)
}

func (c *sshCerts) createKey() error {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}

	block, err := ssh.MarshalPrivateKey(private, "panda")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(c.dir, ".id_ed25519-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()

	_, err = tmp.Write(pem.EncodeToMemory(block))
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		return err
	}

	if err := os.Link(tmp.Name(), c.keyPath()); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}

	return nil
}

func (c *sshCerts) cached(key ssh.Signer, principal string) *ssh.Certificate {
	data, err := os.ReadFile(c.certPath(principal))
	if err != nil {
		return nil
	}

	pub, _, _, _, err := ssh.ParseAuthorizedKey(data)
	if err != nil {
		return nil
	}

	cert, ok := pub.(*ssh.Certificate)
	if !ok || !bytes.Equal(cert.Key.Marshal(), key.PublicKey().Marshal()) || !slices.Contains(cert.ValidPrincipals, principal) {
		return nil
	}

	if cert.ValidBefore != ssh.CertTimeInfinity && time.Until(time.Unix(int64(cert.ValidBefore), 0)) < sshCertMinRemaining {
		return nil
	}

	return cert
}

// issue exchanges a new token for every certificate because step-ca accepts
// each one-time token once.
func (c *sshCerts) issue(ctx context.Context, s *session, cfg *access.SSH, key ssh.Signer, principal string) (*ssh.Certificate, error) {
	lifetime := sshPeopleLifetime
	if d, err := time.ParseDuration(cfg.Lifetime); err == nil && d > 0 {
		lifetime = d
	}

	if s.subjectCommand != "" {
		lifetime = min(lifetime, sshAgentLifetime)
	}

	tokens, err := s.Exchange(ctx, cfg.Audience)
	if err != nil {
		return nil, fmt.Errorf("getting a token for the SSH CA: %w", err)
	}

	cert, err := signSSHCertificate(ctx, cfg.CAURL, tokens.AccessToken, key.PublicKey(), principal, lifetime)
	if err != nil {
		return nil, err
	}

	if err := writeFileAtomic(c.certPath(principal), ssh.MarshalAuthorizedKey(cert)); err != nil {
		return nil, fmt.Errorf("caching SSH certificate: %w", err)
	}

	return cert, nil
}

func (c *sshCerts) signer(ctx context.Context, s *session, cfg *access.SSH, principal string) (ssh.Signer, error) {
	key, err := c.key()
	if err != nil {
		return nil, err
	}

	cert := c.cached(key, principal)
	if cert == nil {
		if cert, err = c.issue(ctx, s, cfg, key, principal); err != nil {
			return nil, err
		}
	}

	return ssh.NewCertSigner(cert, key)
}

func signSSHCertificate(ctx context.Context, caURL, token string, key ssh.PublicKey, principal string, lifetime time.Duration) (*ssh.Certificate, error) {
	body, err := json.Marshal(struct {
		PublicKey   []byte   `json:"publicKey"`
		OTT         string   `json:"ott"`
		CertType    string   `json:"certType"`
		Principals  []string `json:"principals"`
		ValidBefore string   `json:"validBefore"`
	}{key.Marshal(), token, "user", []string{principal}, lifetime.String()})
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, sshCATimeout)
	defer cancel()

	endpoint := strings.TrimRight(caURL, "/") + "/1.0/ssh/sign"

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("asking %s for a certificate: %w", caURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("reading the SSH CA's answer: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var refusal struct {
			Message string `json:"message"`
		}

		if json.Unmarshal(data, &refusal) != nil || refusal.Message == "" {
			refusal.Message = strings.TrimSpace(string(data))
		}

		return nil, fmt.Errorf("%s refused a certificate for %s (status %d): %s", caURL, principal, resp.StatusCode, refusal.Message)
	}

	var signed struct {
		Certificate string `json:"crt"`
	}

	if err := json.Unmarshal(data, &signed); err != nil {
		return nil, fmt.Errorf("decoding the SSH CA's answer: %w", err)
	}

	wire, err := base64.StdEncoding.DecodeString(signed.Certificate)
	if err != nil {
		return nil, fmt.Errorf("decoding the SSH certificate: %w", err)
	}

	pub, err := ssh.ParsePublicKey(wire)
	if err != nil {
		return nil, fmt.Errorf("parsing the SSH certificate: %w", err)
	}

	cert, ok := pub.(*ssh.Certificate)
	if !ok || cert.CertType != ssh.UserCert || !bytes.Equal(cert.Key.Marshal(), key.Marshal()) {
		return nil, fmt.Errorf("%s answered with something other than a user certificate for this key", caURL)
	}

	return cert, nil
}
