// Package access describes how panda signs in to infrastructure outside the
// proxy, such as Kubernetes clusters and SSH. The same entries appear in
// panda's config, in panda-proxy's config, and in the list panda-proxy serves
// to signed-in clients.
package access

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	gossh "golang.org/x/crypto/ssh"
)

// DefaultScope is requested on exchanges when an entry sets no scopes.
const DefaultScope = "openid"

var (
	hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*$`)
	userPattern     = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]*$`)
)

// Entry is one sign-in at an OIDC issuer and the targets it reaches. People
// sign in at IssuerURL with ClientID using the device flow. A subject-token
// command's tokens are exchanged at SubjectTokenIssuerURL with
// SubjectTokenClientID instead, which default to IssuerURL and ClientID.
type Entry struct {
	IssuerURL             string   `yaml:"issuer_url" json:"issuer_url"`
	ClientID              string   `yaml:"client_id" json:"client_id"`
	SubjectTokenIssuerURL string   `yaml:"subject_token_issuer_url,omitempty" json:"subject_token_issuer_url,omitempty"`
	SubjectTokenClientID  string   `yaml:"subject_token_client_id,omitempty" json:"subject_token_client_id,omitempty"`
	Scopes                []string `yaml:"scopes,omitempty" json:"scopes,omitempty"`

	// SubjectTokenCommand is a shell command that prints a subject token. It
	// is only read from local config: panda never serves it or takes it from
	// a served list.
	SubjectTokenCommand string `yaml:"subject_token_command,omitempty" json:"-"`

	Kubernetes []Cluster `yaml:"kubernetes,omitempty" json:"kubernetes,omitempty"`
	SSH        *SSH      `yaml:"ssh,omitempty" json:"ssh,omitempty"`
}

// Cluster is a Kubernetes API server that accepts tokens exchanged for
// Audience. Name names its kubeconfig context, cluster and user.
type Cluster struct {
	Name                     string `yaml:"name" json:"name"`
	Server                   string `yaml:"server" json:"server"`
	Audience                 string `yaml:"audience" json:"audience"`
	CertificateAuthorityData string `yaml:"certificate_authority_data,omitempty" json:"certificate_authority_data,omitempty"`
}

// SSH is an SSH certificate authority that signs certificates for tokens
// exchanged for Audience, and the jump host in front of the hosts in Domains.
type SSH struct {
	CAURL       string   `yaml:"ca_url" json:"ca_url"`
	Audience    string   `yaml:"audience" json:"audience"`
	Jump        string   `yaml:"jump,omitempty" json:"jump,omitempty"`
	JumpHostKey string   `yaml:"jump_host_key,omitempty" json:"jump_host_key,omitempty"`
	Domains     []string `yaml:"domains,omitempty" json:"domains,omitempty"`
	User        string   `yaml:"user,omitempty" json:"user,omitempty"`
	Lifetime    string   `yaml:"lifetime,omitempty" json:"lifetime,omitempty"`
}

// ExchangeClient returns the issuer and client that exchange this entry's
// subject tokens: the subject-token client when withCommand is set, and the
// sign-in client otherwise.
func (e Entry) ExchangeClient(withCommand bool) (issuerURL, clientID string) {
	issuerURL, clientID = e.IssuerURL, e.ClientID
	if !withCommand {
		return issuerURL, clientID
	}

	if e.SubjectTokenIssuerURL != "" {
		issuerURL = e.SubjectTokenIssuerURL
	}

	if e.SubjectTokenClientID != "" {
		clientID = e.SubjectTokenClientID
	}

	return issuerURL, clientID
}

// EffectiveScopes returns the scopes requested on exchanges.
func (e Entry) EffectiveScopes() []string {
	if len(e.Scopes) == 0 {
		return []string{DefaultScope}
	}

	return e.Scopes
}

func (e Entry) key() string {
	return strings.TrimRight(strings.TrimSpace(e.IssuerURL), "/") + "\n" + strings.TrimSpace(e.ClientID)
}

// Merge applies local entries on top of served ones. Entries match on issuer
// URL (ignoring a trailing slash) and client ID. A local entry's non-empty
// fields replace the matching served entry's, its clusters replace served
// clusters with the same name and add the rest, and its ssh block replaces the
// served one. A local cluster also removes a served cluster of the same name
// from every other entry. Local entries that match no served entry are added
// after the served ones. Served subject-token commands are dropped.
func Merge(served, local []Entry) []Entry {
	localByKey := make(map[string]Entry, len(local))
	localCluster := make(map[string]string)

	for _, entry := range local {
		localByKey[entry.key()] = entry

		for _, cluster := range entry.Kubernetes {
			localCluster[cluster.Name] = entry.key()
		}
	}

	merged := make([]Entry, 0, len(served)+len(local))
	servedKeys := make(map[string]bool, len(served))

	for _, entry := range served {
		key := entry.key()
		servedKeys[key] = true

		entry.SubjectTokenCommand = ""
		entry.Kubernetes = cloneClusters(entry.Kubernetes)

		if override, ok := localByKey[key]; ok {
			entry = overlay(entry, override)
		}

		kept := entry.Kubernetes[:0]
		for _, cluster := range entry.Kubernetes {
			if owner, ok := localCluster[cluster.Name]; !ok || owner == key {
				kept = append(kept, cluster)
			}
		}

		entry.Kubernetes = kept
		merged = append(merged, entry)
	}

	for _, entry := range local {
		if !servedKeys[entry.key()] {
			merged = append(merged, entry)
		}
	}

	return merged
}

func overlay(base, override Entry) Entry {
	setIfEmpty := func(dst *string, src string) {
		if src != "" {
			*dst = src
		}
	}

	setIfEmpty(&base.SubjectTokenIssuerURL, override.SubjectTokenIssuerURL)
	setIfEmpty(&base.SubjectTokenClientID, override.SubjectTokenClientID)
	setIfEmpty(&base.SubjectTokenCommand, override.SubjectTokenCommand)

	if len(override.Scopes) > 0 {
		base.Scopes = override.Scopes
	}

	if override.SSH != nil {
		base.SSH = override.SSH
	}

	for _, cluster := range override.Kubernetes {
		replaced := false

		for i := range base.Kubernetes {
			if base.Kubernetes[i].Name == cluster.Name {
				base.Kubernetes[i] = cluster
				replaced = true
			}
		}

		if !replaced {
			base.Kubernetes = append(base.Kubernetes, cluster)
		}
	}

	return base
}

func cloneClusters(clusters []Cluster) []Cluster {
	return append([]Cluster(nil), clusters...)
}

// Validate checks that every entry names its issuer and client, that every
// cluster and ssh block is complete, and that no issuer and client pair,
// cluster name or SSH domain appears twice.
func Validate(entries []Entry) error {
	var errs []error

	keys := make(map[string]bool, len(entries))
	names := make(map[string]bool)
	domains := make(map[string]bool)

	for i, entry := range entries {
		at := fmt.Sprintf("access[%d]", i)

		errs = append(errs, checkURL(at+".issuer_url", entry.IssuerURL, true))
		errs = append(errs, checkURL(at+".subject_token_issuer_url", entry.SubjectTokenIssuerURL, false))

		if strings.TrimSpace(entry.ClientID) == "" {
			errs = append(errs, fmt.Errorf("%s.client_id is required", at))
		}

		if keys[entry.key()] {
			errs = append(errs, fmt.Errorf("%s repeats issuer %s with client %s", at, entry.IssuerURL, entry.ClientID))
		}

		keys[entry.key()] = true

		for j, cluster := range entry.Kubernetes {
			cat := fmt.Sprintf("%s.kubernetes[%d]", at, j)

			if strings.TrimSpace(cluster.Name) == "" {
				errs = append(errs, fmt.Errorf("%s.name is required", cat))
			} else if names[cluster.Name] {
				errs = append(errs, fmt.Errorf("%s.name %q is used by another cluster", cat, cluster.Name))
			}

			names[cluster.Name] = true

			errs = append(errs, checkURL(cat+".server", cluster.Server, true))

			if strings.TrimSpace(cluster.Audience) == "" {
				errs = append(errs, fmt.Errorf("%s.audience is required", cat))
			}

			if cluster.CertificateAuthorityData != "" {
				if _, err := base64.StdEncoding.DecodeString(cluster.CertificateAuthorityData); err != nil {
					errs = append(errs, fmt.Errorf("%s.certificate_authority_data is not base64: %w", cat, err))
				}
			}
		}

		if entry.SSH != nil {
			errs = append(errs, validateSSH(at+".ssh", *entry.SSH, domains))
		}
	}

	return errors.Join(errs...)
}

func validateSSH(at string, ssh SSH, domains map[string]bool) error {
	errs := []error{checkURL(at+".ca_url", ssh.CAURL, true)}

	if strings.TrimSpace(ssh.Audience) == "" {
		errs = append(errs, fmt.Errorf("%s.audience is required", at))
	}

	if len(ssh.Domains) == 0 {
		errs = append(errs, fmt.Errorf("%s.domains needs at least one domain", at))
	}

	for j, domain := range ssh.Domains {
		switch {
		case !hostnamePattern.MatchString(domain):
			errs = append(errs, fmt.Errorf("%s.domains[%d] %q is not a domain name", at, j, domain))
		case domains[domain]:
			errs = append(errs, fmt.Errorf("%s.domains[%d] %q is used by another entry", at, j, domain))
		}

		domains[domain] = true
	}

	if ssh.User != "" && !userPattern.MatchString(ssh.User) {
		errs = append(errs, fmt.Errorf("%s.user %q is not a user name", at, ssh.User))
	}

	if ssh.Jump != "" {
		if _, _, err := ssh.JumpHost(); err != nil {
			errs = append(errs, fmt.Errorf("%s.jump: %w", at, err))
		}
	}

	if ssh.JumpHostKey != "" {
		if _, _, _, _, err := gossh.ParseAuthorizedKey([]byte(ssh.JumpHostKey)); err != nil {
			errs = append(errs, fmt.Errorf("%s.jump_host_key is not an SSH public key: %w", at, err))
		}
	}

	if ssh.Lifetime != "" {
		if d, err := time.ParseDuration(ssh.Lifetime); err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s.lifetime must be a positive duration, got %q", at, ssh.Lifetime))
		}
	}

	return errors.Join(errs...)
}

// JumpHost splits Jump, [user@]host[:port], into its user and its host:port.
// The port defaults to 22 and the user to empty.
func (s SSH) JumpHost() (user, address string, err error) {
	user, host, found := strings.Cut(s.Jump, "@")
	if !found {
		user, host = "", s.Jump
	}

	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(strings.Trim(host, "[]"), "22")
	}

	name, port, err := net.SplitHostPort(host)
	number, portErr := strconv.Atoi(port)

	switch {
	case err != nil, portErr != nil, number < 1, number > 65535,
		!hostnamePattern.MatchString(name) && net.ParseIP(name) == nil,
		found && !userPattern.MatchString(user):
		return "", "", fmt.Errorf("%q is not [user@]host[:port]", s.Jump)
	}

	return user, host, nil
}

func checkURL(field, value string, required bool) error {
	if strings.TrimSpace(value) == "" {
		if required {
			return fmt.Errorf("%s is required", field)
		}

		return nil
	}

	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("%s must be an http or https URL, got %q", field, value)
	}

	return nil
}
