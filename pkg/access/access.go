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
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	cryptossh "golang.org/x/crypto/ssh"
)

// DefaultScope is requested on exchanges when an entry sets no scopes.
const DefaultScope = "openid"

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

	Kubernetes []Cluster  `yaml:"kubernetes,omitempty" json:"kubernetes,omitempty"`
	SSH        *SSH       `yaml:"ssh,omitempty" json:"ssh,omitempty"`
	Approvals  *Approvals `yaml:"approvals,omitempty" json:"approvals,omitempty"`

	// Local is set by Merge on entries that local config names. A subject
	// token command runs only for these entries, since their issuer and
	// client, and their subject token issuer and client, come from local
	// config.
	Local bool `yaml:"-" json:"-"`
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

// Approvals is a service that takes requests for time-limited access, with a
// token exchanged for Audience, and has a person approve them in a browser.
type Approvals struct {
	URL      string `yaml:"url" json:"url"`
	Audience string `yaml:"audience" json:"audience"`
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

// DomainsOverlap reports whether one SSH domain is the other, or under it,
// ignoring case, so that a host can end in both.
func DomainsOverlap(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)

	return a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a)
}

// Merge applies local entries on top of served ones. Entries match on issuer
// URL (ignoring a trailing slash) and client ID. A local entry's non-empty
// fields replace the matching served entry's, its clusters replace served
// clusters with the same name and add the rest, and its ssh and approvals
// blocks replace the served ones. A local cluster also removes a served cluster of the same name
// from every other entry, and a local SSH domain removes every domain that
// overlaps it, the same domain, one under it or one above it, from every other
// entry's ssh block, and a local approvals URL removes the same one from every
// other entry. Local entries that match no served entry are added after
// the served ones. Served subject token commands, issuers and clients are
// dropped, and entries that local config names are marked Local.
func Merge(served, local []Entry) []Entry {
	localByKey := make(map[string]Entry, len(local))
	localCluster := make(map[string]string)
	localDomain := make(map[string]string)
	localApprovals := make(map[string]string)

	for _, entry := range local {
		localByKey[entry.key()] = entry

		for _, cluster := range entry.Kubernetes {
			localCluster[cluster.Name] = entry.key()
		}

		if entry.SSH != nil {
			for _, domain := range entry.SSH.Domains {
				localDomain[domain] = entry.key()
			}
		}

		if entry.Approvals != nil {
			localApprovals[entry.Approvals.key()] = entry.key()
		}
	}

	merged := make([]Entry, 0, len(served)+len(local))
	servedKeys := make(map[string]bool, len(served))

	for _, entry := range served {
		key := entry.key()
		servedKeys[key] = true

		entry.SubjectTokenCommand = ""
		entry.SubjectTokenIssuerURL = ""
		entry.SubjectTokenClientID = ""
		entry.Local = false
		entry.Kubernetes = cloneClusters(entry.Kubernetes)

		if override, ok := localByKey[key]; ok {
			entry = overlay(entry, override)
			entry.Local = true
		}

		kept := entry.Kubernetes[:0]
		for _, cluster := range entry.Kubernetes {
			if owner, ok := localCluster[cluster.Name]; !ok || owner == key {
				kept = append(kept, cluster)
			}
		}

		entry.Kubernetes = kept

		if entry.SSH != nil {
			ssh := *entry.SSH
			ssh.Domains = nil

			for _, domain := range entry.SSH.Domains {
				if !claimedElsewhere(localDomain, domain, key) {
					ssh.Domains = append(ssh.Domains, domain)
				}
			}

			entry.SSH = &ssh
		}

		if entry.Approvals != nil {
			if owner, ok := localApprovals[entry.Approvals.key()]; ok && owner != key {
				entry.Approvals = nil
			}
		}

		merged = append(merged, entry)
	}

	for _, entry := range local {
		if !servedKeys[entry.key()] {
			entry.Local = true
			merged = append(merged, entry)
		}
	}

	return merged
}

func claimedElsewhere(owners map[string]string, domain, key string) bool {
	for owned, owner := range owners {
		if owner != key && DomainsOverlap(owned, domain) {
			return true
		}
	}

	return false
}

// Join concatenates lists from separate sources, such as proxies. It drops
// every entry that shares its issuer and client, a cluster name or an
// approvals URL with an entry of another list, or has an SSH domain that overlaps one of another
// list's, so no source can shadow another's entries or make the joined list
// invalid.
func Join(lists ...[]Entry) []Entry {
	sources := make(map[string]map[int]bool)

	for i, list := range lists {
		for _, entry := range list {
			for _, name := range entry.names() {
				if sources[name] == nil {
					sources[name] = make(map[int]bool)
				}

				sources[name][i] = true
			}
		}
	}

	joined := []Entry{}

	for i, list := range lists {
		var otherDomains []string

		for j, other := range lists {
			if j != i {
				otherDomains = append(otherDomains, sshDomains(other)...)
			}
		}

		for _, entry := range list {
			shared := slices.ContainsFunc(entry.names(), func(name string) bool { return len(sources[name]) > 1 }) ||
				anyOverlap(sshDomains([]Entry{entry}), otherDomains)
			if !shared {
				joined = append(joined, entry)
			}
		}
	}

	return joined
}

func (a Approvals) key() string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(a.URL), "/"))
}

func (e Entry) names() []string {
	names := []string{"client\n" + e.key()}

	for _, cluster := range e.Kubernetes {
		names = append(names, "cluster\n"+cluster.Name)
	}

	if e.Approvals != nil {
		names = append(names, "approvals\n"+e.Approvals.key())
	}

	return names
}

func sshDomains(entries []Entry) []string {
	var domains []string

	for _, entry := range entries {
		if entry.SSH != nil {
			domains = append(domains, entry.SSH.Domains...)
		}
	}

	return domains
}

func anyOverlap(domains, others []string) bool {
	for _, domain := range domains {
		if slices.ContainsFunc(others, func(other string) bool { return DomainsOverlap(domain, other) }) {
			return true
		}
	}

	return false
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

	if override.Approvals != nil {
		base.Approvals = override.Approvals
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
// cluster and ssh block is complete, that no issuer and client pair or cluster
// name appears twice, that no SSH domain overlaps another, and that no field
// holds a control character. URLs must be https, or http on a loopback
// address. The ssh block's user, domains and jump host must be account and
// host names that panda can write into an ssh config and command line as they
// are.
func Validate(entries []Entry) error {
	var errs []error

	keys := make(map[string]bool, len(entries))
	names := make(map[string]bool)
	approvals := make(map[string]bool)

	var domains, domainFields []string

	for i, entry := range entries {
		at := fmt.Sprintf("access[%d]", i)

		errs = append(errs,
			checkURL(at+".issuer_url", entry.IssuerURL, true),
			checkURL(at+".subject_token_issuer_url", entry.SubjectTokenIssuerURL, false),
			checkText(at+".client_id", entry.ClientID),
			checkText(at+".subject_token_client_id", entry.SubjectTokenClientID),
			checkText(at+".scopes", entry.Scopes...),
		)

		if strings.TrimSpace(entry.ClientID) == "" {
			errs = append(errs, fmt.Errorf("%s.client_id is required", at))
		}

		if keys[entry.key()] {
			errs = append(errs, fmt.Errorf("%s repeats issuer %q with client %q", at, entry.IssuerURL, entry.ClientID))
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

			errs = append(errs,
				checkText(cat+".name", cluster.Name),
				checkText(cat+".audience", cluster.Audience),
				checkURL(cat+".server", cluster.Server, true),
			)

			if strings.TrimSpace(cluster.Audience) == "" {
				errs = append(errs, fmt.Errorf("%s.audience is required", cat))
			}

			if cluster.CertificateAuthorityData != "" {
				if _, err := base64.StdEncoding.DecodeString(cluster.CertificateAuthorityData); err != nil {
					errs = append(errs, fmt.Errorf("%s.certificate_authority_data is not base64: %w", cat, err))
				}
			}
		}

		if entry.Approvals != nil {
			field := at + ".approvals"

			errs = append(errs, checkURL(field+".url", entry.Approvals.URL, true), checkText(field+".audience", entry.Approvals.Audience))

			if strings.TrimSpace(entry.Approvals.Audience) == "" {
				errs = append(errs, fmt.Errorf("%s.audience is required", field))
			}

			if u, err := url.Parse(entry.Approvals.URL); err == nil && (u.RawQuery != "" || u.Fragment != "" || u.User != nil) {
				errs = append(errs, fmt.Errorf("%s.url must have no user, query or fragment, got %q", field, entry.Approvals.URL))
			}

			if approvals[entry.Approvals.key()] {
				errs = append(errs, fmt.Errorf("%s.url %q is used by another entry", field, entry.Approvals.URL))
			}

			approvals[entry.Approvals.key()] = true
		}

		if entry.SSH != nil {
			errs = append(errs, validateSSH(at+".ssh", *entry.SSH))

			for j, domain := range entry.SSH.Domains {
				field := fmt.Sprintf("%s.ssh.domains[%d]", at, j)

				if k := slices.IndexFunc(domains, func(seen string) bool { return DomainsOverlap(seen, domain) }); k >= 0 {
					errs = append(errs, fmt.Errorf("%s %q overlaps %s %q: each host must match one SSH domain", field, domain, domainFields[k], domains[k]))
				}

				domains = append(domains, domain)
				domainFields = append(domainFields, field)
			}
		}
	}

	return errors.Join(errs...)
}

func validateSSH(at string, ssh SSH) error {
	errs := []error{
		checkURL(at+".ca_url", ssh.CAURL, true),
		checkText(at+".audience", ssh.Audience),
		checkText(at+".jump_host_key", ssh.JumpHostKey),
		checkText(at+".lifetime", ssh.Lifetime),
	}

	if strings.TrimSpace(ssh.Audience) == "" {
		errs = append(errs, fmt.Errorf("%s.audience is required", at))
	}

	if ssh.Lifetime != "" {
		if _, err := time.ParseDuration(ssh.Lifetime); err != nil {
			errs = append(errs, fmt.Errorf("%s.lifetime: %w", at, err))
		}
	}

	if ssh.JumpHostKey != "" {
		if _, _, _, _, err := cryptossh.ParseAuthorizedKey([]byte(ssh.JumpHostKey)); err != nil {
			errs = append(errs, fmt.Errorf("%s.jump_host_key is not an SSH public key such as \"ssh-ed25519 AAAA...\": %w", at, err))
		}
	}

	if ssh.User != "" && !ValidAccount(ssh.User) {
		errs = append(errs, fmt.Errorf("%s.user %q is not an account name: use letters, digits, '.', '_' and '-'", at, ssh.User))
	}

	for i, domain := range ssh.Domains {
		if !ValidHostname(domain) {
			errs = append(errs, fmt.Errorf("%s.domains[%d] %q is not a DNS name", at, i, domain))
		}
	}

	if ssh.Jump != "" {
		errs = append(errs, checkJump(at+".jump", ssh.Jump))
	}

	return errors.Join(errs...)
}

var (
	accountName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
	dnsName     = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)
)

// ValidAccount reports whether name is an account name: letters, digits,
// '.', '_' and '-', starting with a letter, digit or '_'.
func ValidAccount(name string) bool {
	return accountName.MatchString(name)
}

// ValidHostname reports whether name is a DNS name: labels of letters, digits
// and inner '-', joined by dots.
func ValidHostname(name string) bool {
	return len(name) <= 253 && dnsName.MatchString(name)
}

func checkJump(field, jump string) error {
	user, hostPort, hasUser := strings.Cut(jump, "@")
	if !hasUser {
		hostPort = jump
	}

	host, port, err := net.SplitHostPort(hostPort)
	if err != nil {
		host, port = hostPort, "22"
	}

	n, err := strconv.Atoi(port)

	switch {
	case hasUser && !ValidAccount(user),
		!ValidHostname(host) && net.ParseIP(host) == nil,
		err != nil || n < 1 || n > 65535:
		return fmt.Errorf("%s must be [USER@]HOST[:PORT] with an account name, a host name or IP address, and a numeric port, got %q", field, jump)
	}

	return nil
}

func checkText(field string, values ...string) error {
	for _, value := range values {
		if strings.ContainsFunc(value, unicode.IsControl) {
			return fmt.Errorf("%s has a control character: %q", field, value)
		}
	}

	return nil
}

func checkURL(field, value string, required bool) error {
	if strings.TrimSpace(value) == "" {
		if required {
			return fmt.Errorf("%s is required", field)
		}

		return nil
	}

	if err := checkText(field, value); err != nil {
		return err
	}

	u, err := url.Parse(value)
	if err != nil || u.Host == "" || (u.Scheme != "https" && (u.Scheme != "http" || !isLoopback(u.Hostname()))) {
		return fmt.Errorf("%s must be an https URL, or http on a loopback address, got %q", field, value)
	}

	return nil
}

func isLoopback(host string) bool {
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}
