package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/configpath"
)

const acceptChangesFlag = "accept-changes"

type accessPins struct {
	Clusters map[string]clusterPin `json:"clusters,omitempty"`
	SSH      map[string]sshPin     `json:"ssh,omitempty"`

	Approvals []approvalsPin `json:"approvals,omitempty"`
}

type clusterPin struct {
	IssuerURL string `json:"issuer_url"`
	ClientID  string `json:"client_id"`
	Server    string `json:"server"`
	Audience  string `json:"audience,omitempty"`
}

func (p clusterPin) accepts(served clusterPin) bool {
	if p.Audience == "" {
		p.Audience = served.Audience
	}

	return p == served
}

type sshPin struct {
	IssuerURL   string `json:"issuer_url"`
	ClientID    string `json:"client_id"`
	CAURL       string `json:"ca_url"`
	Jump        string `json:"jump,omitempty"`
	JumpHostKey string `json:"jump_host_key,omitempty"`
	Audience    string `json:"audience,omitempty"`
}

func (p sshPin) accepts(served sshPin) bool {
	if p.Audience == "" {
		p.Audience = served.Audience
	}

	return p == served
}

type approvalsPin struct {
	IssuerURL string `json:"issuer_url"`
	ClientID  string `json:"client_id"`
	URL       string `json:"url"`
	Audience  string `json:"audience"`
}

type localDestinations struct {
	clusters  map[string]bool
	domains   map[string]bool
	approvals map[string]bool
}

func localDestinationsOf(local []access.Entry) localDestinations {
	dest := localDestinations{clusters: map[string]bool{}, domains: map[string]bool{}, approvals: map[string]bool{}}

	for _, entry := range local {
		for _, cluster := range entry.Kubernetes {
			dest.clusters[cluster.Name] = true
		}

		if entry.SSH != nil {
			for _, domain := range entry.SSH.Domains {
				dest.domains[strings.ToLower(domain)] = true
			}
		}

		if entry.Approvals != nil {
			dest.approvals[trimURL(entry.Approvals.URL)] = true
		}
	}

	return dest
}

func pinsPath() string {
	return filepath.Join(configpath.DefaultConfigDir(), "access_pins.json")
}

func pinClusters(entries []access.Entry, local localDestinations, accept bool, rerun string) error {
	return updatePins(rerun, func(pins *accessPins) []string {
		var changed []string

		for _, entry := range entries {
			for _, cluster := range entry.Kubernetes {
				pin := clusterPin{IssuerURL: trimURL(entry.IssuerURL), ClientID: entry.ClientID, Server: cluster.Server, Audience: cluster.Audience}

				old, ok := pins.Clusters[cluster.Name]
				if ok && !old.accepts(pin) && !accept && !local.clusters[cluster.Name] {
					changed = append(changed, describeChanges("cluster "+cluster.Name, [][3]string{
						{"issuer", old.IssuerURL + " (client " + old.ClientID + ")", pin.IssuerURL + " (client " + pin.ClientID + ")"},
						{"server", old.Server, pin.Server},
						{"audience", orUnpinned(old.Audience, pin.Audience), pin.Audience},
					})...)

					continue
				}

				pins.Clusters[cluster.Name] = pin
			}
		}

		return changed
	})
}

func pinSSHDomains(entries []access.Entry, only string, local localDestinations, accept bool, rerun string) error {
	return updatePins(rerun, func(pins *accessPins) []string {
		var changed []string

		for _, entry := range entries {
			if entry.SSH == nil {
				continue
			}

			for _, domain := range entry.SSH.Domains {
				domain = strings.ToLower(domain)
				if only != "" && domain != only {
					continue
				}

				pin := sshPin{
					IssuerURL:   trimURL(entry.IssuerURL),
					ClientID:    entry.ClientID,
					CAURL:       entry.SSH.CAURL,
					Jump:        entry.SSH.Jump,
					JumpHostKey: jumpKeyFingerprint(entry.SSH.JumpHostKey),
					Audience:    entry.SSH.Audience,
				}

				var differing []string

				for _, pinned := range slices.Sorted(maps.Keys(pins.SSH)) {
					if access.DomainsOverlap(pinned, domain) && !pins.SSH[pinned].accepts(pin) {
						differing = append(differing, pinned)
					}
				}

				if len(differing) > 0 && !accept && !local.domains[domain] {
					for _, pinned := range differing {
						old, what := pins.SSH[pinned], "ssh "+domain
						if pinned != domain {
							what += " (overlaps pinned " + pinned + ")"
						}

						changed = append(changed, describeChanges(what, [][3]string{
							{"issuer", old.IssuerURL + " (client " + old.ClientID + ")", pin.IssuerURL + " (client " + pin.ClientID + ")"},
							{"CA", old.CAURL, pin.CAURL},
							{"jump host", old.Jump, pin.Jump},
							{"jump host key", old.JumpHostKey, pin.JumpHostKey},
							{"audience", orUnpinned(old.Audience, pin.Audience), pin.Audience},
						})...)
					}

					continue
				}

				if accept {
					for _, pinned := range differing {
						delete(pins.SSH, pinned)
					}
				}

				pins.SSH[domain] = pin
			}
		}

		return changed
	})
}

func pinApprovals(entries []access.Entry, service string, local localDestinations, accept bool, stderr io.Writer) error {
	var (
		listed []approvalsPin
		used   approvalsPin
		clash  string
	)

	for _, entry := range entries {
		if entry.Approvals == nil {
			continue
		}

		pin := approvalsPin{
			IssuerURL: trimURL(entry.IssuerURL),
			ClientID:  entry.ClientID,
			URL:       trimURL(entry.Approvals.URL),
			Audience:  entry.Approvals.Audience,
		}
		listed = append(listed, pin)

		if pin.URL == trimURL(service) {
			used = pin
		}
	}

	accepted := false

	err := updatePins(fmt.Sprintf("panda access list --url %s --%s", used.URL, acceptChangesFlag), func(pins *accessPins) []string {
		if clash = pinnedAudienceOwner(*pins, used.Audience); clash != "" || slices.Contains(pins.Approvals, used) {
			return nil
		}

		sameService := func(old approvalsPin) bool {
			return old.URL == used.URL || (old.IssuerURL == used.IssuerURL && old.ClientID == used.ClientID)
		}

		if !accept && !local.approvals[used.URL] {
			if i := slices.IndexFunc(pins.Approvals, sameService); i >= 0 {
				old := pins.Approvals[i]

				return describeChanges("approvals", [][3]string{
					{"issuer", old.IssuerURL + " (client " + old.ClientID + ")", used.IssuerURL + " (client " + used.ClientID + ")"},
					{"URL", old.URL, used.URL},
					{"audience", old.Audience, used.Audience},
				})
			}

			return []string{"approvals: " + used.String() + " is new"}
		}

		pins.Approvals = slices.DeleteFunc(pins.Approvals, func(old approvalsPin) bool {
			return sameService(old) || (accept && !slices.Contains(listed, old))
		})
		pins.Approvals = append(pins.Approvals, used)
		accepted = accept

		return nil
	})
	if clash != "" {
		return &audienceClashError{audience: used.Audience, owner: clash, url: used.URL}
	}

	if err == nil && accepted {
		_, _ = fmt.Fprintf(stderr, "Accepted the approvals service %s.\n", printable(used.String()))
	}

	return err
}

func (p approvalsPin) String() string {
	return fmt.Sprintf("%s (audience %s, issuer %s, client %s)", p.URL, p.Audience, p.IssuerURL, p.ClientID)
}

func pinnedAudienceOwner(pins accessPins, audience string) string {
	for _, name := range slices.Sorted(maps.Keys(pins.Clusters)) {
		if access.SameAudience(pins.Clusters[name].Audience, audience) {
			return "cluster " + name
		}
	}

	for _, domain := range slices.Sorted(maps.Keys(pins.SSH)) {
		if access.SameAudience(pins.SSH[domain].Audience, audience) {
			return "ssh " + domain
		}
	}

	return ""
}

type audienceClashError struct {
	audience, owner, url string
}

func (e *audienceClashError) Error() string {
	return fmt.Sprintf("the access list asks for a token for %s, audience %s, to send to the approvals service at %s; panda never sends it there", e.owner, e.audience, e.url)
}

func checkClusterServer(name, server string) error {
	pins, err := readPins(pinsPath())
	if err != nil {
		return err
	}

	pin, ok := pins.Clusters[name]
	if !ok || server == "" || pin.Server == server {
		return nil
	}

	return &pinsChangedError{
		changed: describeChanges("cluster "+name, [][3]string{{"server", pin.Server, server}}),
		rerun:   "panda kube setup --" + acceptChangesFlag,
	}
}

func updatePins(rerun string, update func(*accessPins) []string) error {
	path := pinsPath()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	unlock, _, err := lockFile(path+".lock", true)
	if err != nil {
		return err
	}
	defer unlock()

	pins, err := readPins(path)
	if err != nil {
		return err
	}

	before, err := json.MarshalIndent(pins, "", "  ")
	if err != nil {
		return err
	}

	if changed := update(&pins); len(changed) > 0 {
		return &pinsChangedError{changed: changed, rerun: rerun}
	}

	after, err := json.MarshalIndent(pins, "", "  ")
	if err != nil || bytes.Equal(before, after) {
		return err
	}

	return writeFileAtomic(path, append(after, '\n'))
}

func readPins(path string) (accessPins, error) {
	pins := accessPins{Clusters: map[string]clusterPin{}, SSH: map[string]sshPin{}}

	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return pins, nil
	}

	if err == nil {
		err = json.Unmarshal(data, &pins)
	}

	if err != nil {
		return pins, fmt.Errorf("reading pinned destinations %s: %w", path, err)
	}

	if pins.Clusters == nil {
		pins.Clusters = map[string]clusterPin{}
	}

	if pins.SSH == nil {
		pins.SSH = map[string]sshPin{}
	}

	return pins, nil
}

type pinsChangedError struct {
	changed []string
	rerun   string
}

func (e *pinsChangedError) Error() string {
	return "the access list has destinations that you haven't accepted:\n  " + strings.Join(e.changed, "\n  ") +
		"\ncheck them, then run '" + e.rerun + "' to accept them"
}

func describeChanges(what string, fields [][3]string) []string {
	var changed []string

	for _, field := range fields {
		if field[1] != field[2] {
			changed = append(changed, fmt.Sprintf("%s: %s was %s, now %s", what, field[0], orNone(field[1]), orNone(field[2])))
		}
	}

	return changed
}

func orUnpinned(pinned, served string) string {
	if pinned == "" {
		return served
	}

	return pinned
}

func orNone(value string) string {
	if value == "" {
		return "none"
	}

	return value
}

func trimURL(value string) string {
	return strings.TrimRight(strings.TrimSpace(value), "/")
}

func jumpKeyFingerprint(authorizedKey string) string {
	if authorizedKey == "" {
		return ""
	}

	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(authorizedKey))
	if err != nil {
		return authorizedKey
	}

	return ssh.FingerprintSHA256(key)
}

func printDestinations(w io.Writer, entries []access.Entry) {
	for _, entry := range entries {
		_, _ = fmt.Fprintf(w, "%s (client %s)\n", entry.IssuerURL, entry.ClientID)

		if entry.SubjectTokenIssuerURL != "" || entry.SubjectTokenClientID != "" {
			issuer, client := entry.ExchangeClient(true)
			_, _ = fmt.Fprintf(w, "  subject tokens: %s (client %s)\n", issuer, client)
		}

		for _, cluster := range entry.Kubernetes {
			_, _ = fmt.Fprintf(w, "  cluster %s: %s\n", cluster.Name, cluster.Server)
		}

		if entry.SSH == nil || len(entry.SSH.Domains) == 0 {
			continue
		}

		line := fmt.Sprintf("  ssh %s: CA %s", strings.Join(entry.SSH.Domains, ", "), entry.SSH.CAURL)
		if entry.SSH.Jump != "" {
			line += fmt.Sprintf(", jump host %s (%s)", entry.SSH.Jump, orNone(jumpKeyFingerprint(entry.SSH.JumpHostKey)))
		}

		_, _ = fmt.Fprintln(w, line)
	}
}
