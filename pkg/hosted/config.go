// Package hosted runs panda as a hosted service for personal agents: an
// OAuth 2.1 authorization server whose grants people approve in a web UI,
// sign-in through an upstream OIDC identity provider, and per-request
// delegated credentials towards the proxy.
package hosted

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ethpandaops/panda/pkg/clusters"
)

// Config configures hosted mode.
type Config struct {
	// BaseURL is the public URL people and agents reach the server on. It is
	// the OAuth issuer and the MCP resource's origin.
	BaseURL string `yaml:"base_url"`
	// DatabaseURL is the Postgres connection string for grants, clients and
	// sessions.
	DatabaseURL string `yaml:"database_url"`
	// Upstream is the identity provider people sign in with.
	Upstream UpstreamConfig `yaml:"upstream"`
	// SigningKeyFile holds a PEM-encoded P-256 private key. It signs OAuth
	// tokens and the delegation assertions the proxy verifies.
	SigningKeyFile string `yaml:"signing_key_file"`
	// EncryptionKey is a base64-encoded 32-byte key that encrypts stored
	// upstream refresh tokens and opaque access tokens.
	EncryptionKey string `yaml:"encryption_key"`
	// Admins can see usage across all people.
	Admins AdminsConfig `yaml:"admins,omitempty"`
	// IdleExpiry ends a connection that has not been used for this long.
	IdleExpiry time.Duration `yaml:"idle_expiry,omitempty"`
	// AccessTokenTTL is the lifetime of agent access tokens.
	AccessTokenTTL time.Duration `yaml:"access_token_ttl,omitempty"`
	// UpstreamRefreshInterval bounds how long a person's upstream access
	// token is reused before it is refreshed, so a revoked upstream session
	// stops agents within this interval.
	UpstreamRefreshInterval time.Duration `yaml:"upstream_refresh_interval,omitempty"`
	// ClientIP says where rate limits read a client's address from when the
	// server runs behind a reverse proxy.
	ClientIP ClientIPConfig `yaml:"client_ip,omitempty"`
	// Clusters lets people allow a connection to run kubectl and SSH commands
	// as their agent. Without it, nobody sees that it exists.
	Clusters *clusters.Config `yaml:"clusters,omitempty"`
}

// ClientIPConfig trusts a header that a reverse proxy sets to the client's
// address. The header must carry exactly one address, such as X-Real-Ip, and
// is read only on connections from TrustedProxies.
type ClientIPConfig struct {
	Header         string   `yaml:"header,omitempty"`
	TrustedProxies []string `yaml:"trusted_proxies,omitempty"`
}

// UpstreamConfig is the OIDC client hosted panda signs people in with.
type UpstreamConfig struct {
	IssuerURL    string   `yaml:"issuer_url"`
	ClientID     string   `yaml:"client_id"`
	ClientSecret string   `yaml:"client_secret"`
	Scopes       []string `yaml:"scopes,omitempty"`
}

// AdminsConfig lists who may see usage across all people.
type AdminsConfig struct {
	Principals []string `yaml:"principals,omitempty"`
	Groups     []string `yaml:"groups,omitempty"`
}

const (
	defaultIdleExpiry              = 90 * 24 * time.Hour
	defaultAccessTokenTTL          = 15 * time.Minute
	defaultUpstreamRefreshInterval = 15 * time.Minute
)

// ApplyDefaults fills unset durations.
func (c *Config) ApplyDefaults() {
	c.BaseURL = strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")

	if c.IdleExpiry <= 0 {
		c.IdleExpiry = defaultIdleExpiry
	}

	if c.AccessTokenTTL <= 0 {
		c.AccessTokenTTL = defaultAccessTokenTTL
	}

	if c.UpstreamRefreshInterval <= 0 {
		c.UpstreamRefreshInterval = defaultUpstreamRefreshInterval
	}

	if len(c.Upstream.Scopes) == 0 {
		c.Upstream.Scopes = []string{"openid", "profile", "email", "offline_access"}
	}
}

// Validate reports missing or malformed settings.
func (c *Config) Validate() error {
	var errs []error

	if u, err := url.Parse(c.BaseURL); err != nil || u.Scheme == "" || u.Host == "" {
		errs = append(errs, errors.New("hosted.base_url must be an absolute URL"))
	} else if u.Scheme != "https" && (u.Scheme != "http" || !slices.Contains(loopbackHosts, u.Hostname())) {
		errs = append(errs, errors.New("hosted.base_url must use https; http is only allowed on localhost, 127.0.0.1 or [::1]"))
	}

	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("hosted.database_url is required"))
	}

	if c.Upstream.IssuerURL == "" || c.Upstream.ClientID == "" || c.Upstream.ClientSecret == "" {
		errs = append(errs, errors.New("hosted.upstream needs issuer_url, client_id and client_secret"))
	}

	if c.SigningKeyFile == "" {
		errs = append(errs, errors.New("hosted.signing_key_file is required"))
	}

	if key, err := base64.StdEncoding.DecodeString(c.EncryptionKey); err != nil || len(key) != 32 {
		errs = append(errs, fmt.Errorf("hosted.encryption_key must be 32 bytes, base64-encoded"))
	}

	if (c.ClientIP.Header == "") != (len(c.ClientIP.TrustedProxies) == 0) {
		errs = append(errs, errors.New("hosted.client_ip needs both header and trusted_proxies"))
	}

	if c.Clusters != nil {
		if err := c.Clusters.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("hosted.clusters: %w", err))
		}

		if c.Clusters.EncryptionKey == c.EncryptionKey {
			errs = append(errs, errors.New("hosted.clusters.encryption_key must differ from hosted.encryption_key"))
		}
	}

	for _, p := range c.ClientIP.TrustedProxies {
		if _, err := netip.ParsePrefix(p); err != nil {
			errs = append(errs, fmt.Errorf("hosted.client_ip.trusted_proxies: %q is not a CIDR", p))
		}
	}

	return errors.Join(errs...)
}
