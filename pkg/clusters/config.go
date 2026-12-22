// Package clusters runs kubectl and SSH commands on a hosted panda server for the
// people connected to it, as their agents and with credentials made for each
// command.
package clusters

import (
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ethpandaops/panda/pkg/access"
)

// Config says which clusters and hosts the server reaches, the client people
// approve cluster access at, and who may. The server never takes any of it from
// a proxy.
type Config struct {
	access.Entry `yaml:",inline"`
	// ClientSecret authenticates the client at the issuer.
	ClientSecret string `yaml:"client_secret"`
	// EncryptionKey is a base64-encoded 32-byte key that encrypts stored cluster
	// sign-ins. It must not be the key that encrypts anything else.
	EncryptionKey string `yaml:"encryption_key"`
	// Groups may use cluster access. Everyone else never sees that it exists.
	Groups []string `yaml:"groups"`
}

// Validate reports missing or malformed settings.
func (c *Config) Validate() error {
	errs := []error{access.Validate([]access.Entry{c.Entry})}

	if c.ClientSecret == "" {
		errs = append(errs, errors.New("client_secret is required"))
	}

	if key, err := base64.StdEncoding.DecodeString(c.EncryptionKey); err != nil || len(key) != 32 {
		errs = append(errs, errors.New("encryption_key must be 32 bytes, base64-encoded"))
	}

	if len(c.Groups) == 0 || slices.ContainsFunc(c.Groups, func(group string) bool { return strings.TrimSpace(group) == "" }) {
		errs = append(errs, errors.New("groups must name who may use cluster access"))
	}

	if c.SubjectTokenCommand != "" || c.SubjectTokenIssuerURL != "" || c.SubjectTokenClientID != "" {
		errs = append(errs, errors.New("the server takes no subject token settings: people approve cluster access at issuer_url"))
	}

	if len(c.Kubernetes) == 0 && c.SSH == nil {
		errs = append(errs, errors.New("kubernetes or ssh is required"))
	}

	if c.SSH != nil && c.SSH.Jump != "" && c.SSH.JumpHostKey == "" {
		errs = append(errs, fmt.Errorf("ssh.jump_host_key is required to check the jump host %s", c.SSH.Jump))
	}

	if c.SSH != nil && c.SSH.User == "" {
		errs = append(errs, errors.New("ssh.user is required"))
	}

	return errors.Join(errs...)
}

// Admits reports whether a member of groups may use cluster access.
func (c *Config) Admits(groups []string) bool {
	return c != nil && slices.ContainsFunc(groups, func(group string) bool { return slices.Contains(c.Groups, group) })
}
