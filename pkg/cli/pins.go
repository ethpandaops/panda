package cli

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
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

type sshPin struct {
	IssuerURL   string `json:"issuer_url"`
	ClientID    string `json:"client_id"`
	CAURL       string `json:"ca_url"`
	Jump        string `json:"jump,omitempty"`
	JumpHostKey string `json:"jump_host_key,omitempty"`
	Audience    string `json:"audience,omitempty"`
}

type approvalsPin struct {
	IssuerURL string `json:"issuer_url"`
	ClientID  string `json:"client_id"`
	URL       string `json:"url"`
	Audience  string `json:"audience"`
}

func (p approvalsPin) sameService(other approvalsPin) bool {
	return p.URL == other.URL || (p.IssuerURL == other.IssuerURL && p.ClientID == other.ClientID)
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

func newClusterPin(entry access.Entry, cluster access.Cluster) clusterPin {
	return clusterPin{
		IssuerURL: trimURL(entry.IssuerURL),
		ClientID:  entry.ClientID,
		Server:    cluster.Server,
		Audience:  cluster.Audience,
	}
}

func newSSHPin(entry access.Entry) sshPin {
	return sshPin{
		IssuerURL:   trimURL(entry.IssuerURL),
		ClientID:    entry.ClientID,
		CAURL:       entry.SSH.CAURL,
		Jump:        entry.SSH.Jump,
		JumpHostKey: jumpKeyFingerprint(entry.SSH.JumpHostKey),
		Audience:    entry.SSH.Audience,
	}
}

func newApprovalsPin(entry access.Entry) approvalsPin {
	return approvalsPin{
		IssuerURL: trimURL(entry.IssuerURL),
		ClientID:  entry.ClientID,
		URL:       trimURL(entry.Approvals.URL),
		Audience:  entry.Approvals.Audience,
	}
}

type pinRefusals struct {
	changed []string
	moved   []string
}

func pinClusters(entries, list []access.Entry, local localDestinations, accept bool, rerun string) error {
	return updatePins(list, rerun, func(pinned accessPins, pins *accessPins) pinRefusals {
		var refused pinRefusals

		for _, entry := range entries {
			for _, cluster := range entry.Kubernetes {
				what, pin := "cluster "+cluster.Name, newClusterPin(entry, cluster)

				old, known := pinned.Clusters[cluster.Name]
				if (known && old == pin) || local.clusters[cluster.Name] {
					pins.Clusters[cluster.Name] = pin

					continue
				}

				if holder := pinned.otherHolder(pin.IssuerURL, pin.Audience, pin.Server, func(kind, name string) bool {
					return kind == "cluster" && name == cluster.Name
				}); holder != "" {
					refused.moved = append(refused.moved, describeMove(what, pin.Audience, holder, pin.Server))

					continue
				}

				if accept {
					pins.Clusters[cluster.Name] = pin

					continue
				}

				if !known {
					refused.changed = append(refused.changed, describeNew(what, "server", pin.Server, pin.Audience, pin.IssuerURL, pin.ClientID))

					continue
				}

				refused.changed = append(refused.changed, describeChanges(what, [][3]string{
					{"issuer", old.IssuerURL + " (client " + old.ClientID + ")", pin.IssuerURL + " (client " + pin.ClientID + ")"},
					{"server", old.Server, pin.Server},
					{"audience", old.Audience, pin.Audience},
				})...)
			}
		}

		return refused
	})
}

func pinSSHDomains(entries, list []access.Entry, only string, local localDestinations, accept bool, rerun string) error {
	return updatePins(list, rerun, func(pinned accessPins, pins *accessPins) pinRefusals {
		var refused pinRefusals

		for _, entry := range entries {
			if entry.SSH == nil {
				continue
			}

			pin := newSSHPin(entry)

			for _, domain := range entry.SSH.Domains {
				domain = strings.ToLower(domain)
				if only != "" && domain != only {
					continue
				}

				what := "ssh " + domain

				var overlapping, differing []string

				for _, name := range slices.Sorted(maps.Keys(pinned.SSH)) {
					if access.DomainsOverlap(name, domain) {
						overlapping = append(overlapping, name)

						if pinned.SSH[name] != pin {
							differing = append(differing, name)
						}
					}
				}

				if (len(overlapping) > 0 && len(differing) == 0) || local.domains[domain] {
					pins.SSH[domain] = pin

					continue
				}

				if holder := pinned.otherHolder(pin.IssuerURL, pin.Audience, pin.CAURL, func(kind, name string) bool {
					return kind == "ssh" && slices.Contains(overlapping, name)
				}); holder != "" {
					refused.moved = append(refused.moved, describeMove(what, pin.Audience, holder, pin.CAURL))

					continue
				}

				if accept {
					for _, name := range differing {
						delete(pins.SSH, name)
					}

					pins.SSH[domain] = pin

					continue
				}

				if len(overlapping) == 0 {
					refused.changed = append(refused.changed, describeNew(what, "CA", pin.CAURL, pin.Audience, pin.IssuerURL, pin.ClientID))
				}

				for _, name := range differing {
					old, what := pinned.SSH[name], what
					if name != domain {
						what += " (overlaps pinned " + name + ")"
					}

					refused.changed = append(refused.changed, describeChanges(what, [][3]string{
						{"issuer", old.IssuerURL + " (client " + old.ClientID + ")", pin.IssuerURL + " (client " + pin.ClientID + ")"},
						{"CA", old.CAURL, pin.CAURL},
						{"jump host", old.Jump, pin.Jump},
						{"jump host key", old.JumpHostKey, pin.JumpHostKey},
						{"audience", old.Audience, pin.Audience},
					})...)
				}
			}
		}

		return refused
	})
}

func pinApprovals(entry access.Entry, list []access.Entry, local localDestinations, accept bool, stderr io.Writer) error {
	pin := newApprovalsPin(entry)
	rerun := "panda access list --url " + shellQuote(pin.URL) + " --" + acceptChangesFlag
	accepted := false

	err := updatePins(list, rerun, func(pinned accessPins, pins *accessPins) pinRefusals {
		if slices.Contains(pinned.Approvals, pin) {
			return pinRefusals{}
		}

		if !local.approvals[pin.URL] {
			if holder := pinned.approvalsAudienceHolder(pin); holder != "" {
				return pinRefusals{moved: []string{describeMove("approvals", pin.Audience, holder, pin.URL)}}
			}

			if !accept {
				if i := slices.IndexFunc(pinned.Approvals, pin.sameService); i >= 0 {
					old := pinned.Approvals[i]

					return pinRefusals{changed: describeChanges("approvals", [][3]string{
						{"issuer", old.IssuerURL + " (client " + old.ClientID + ")", pin.IssuerURL + " (client " + pin.ClientID + ")"},
						{"URL", old.URL, pin.URL},
						{"audience", old.Audience, pin.Audience},
					})}
				}

				return pinRefusals{changed: []string{describeNew("approvals", "URL", pin.URL, pin.Audience, pin.IssuerURL, pin.ClientID)}}
			}

			accepted = true
		}

		pins.Approvals = slices.DeleteFunc(pins.Approvals, func(old approvalsPin) bool {
			unlisted := !slices.ContainsFunc(list, func(e access.Entry) bool { return e.Approvals != nil && newApprovalsPin(e) == old })

			return pin.sameService(old) || (accept && unlisted)
		})
		pins.Approvals = append(pins.Approvals, pin)

		return pinRefusals{}
	})
	if err == nil && accepted {
		_, _ = fmt.Fprintf(stderr, "Accepted the approvals service at %s: audience %s, issuer %s (client %s).\n",
			printable(pin.URL), printable(pin.Audience), printable(pin.IssuerURL), printable(pin.ClientID))
	}

	return err
}

func (p accessPins) approvalsAudienceHolder(pin approvalsPin) string {
	for _, name := range slices.Sorted(maps.Keys(p.Clusters)) {
		if access.SameAudience(p.Clusters[name].Audience, pin.Audience) {
			return "cluster " + name + " at " + p.Clusters[name].Server
		}
	}

	for _, name := range slices.Sorted(maps.Keys(p.SSH)) {
		if access.SameAudience(p.SSH[name].Audience, pin.Audience) {
			return "ssh " + name + " at " + p.SSH[name].CAURL
		}
	}

	for _, old := range p.Approvals {
		if !pin.sameService(old) && access.SameAudience(old.Audience, pin.Audience) && sameHost(old.IssuerURL, pin.IssuerURL) {
			return "approvals at " + old.URL
		}
	}

	return ""
}

func (p accessPins) otherHolder(issuerURL, audience, destination string, self func(kind, name string) bool) string {
	if audience == "" {
		return ""
	}

	holder := ""

	for _, name := range slices.Sorted(maps.Keys(p.Clusters)) {
		pin := p.Clusters[name]
		if pin.Audience != audience || !sameHost(pin.IssuerURL, issuerURL) || self("cluster", name) {
			continue
		}

		if pin.Server == destination {
			return ""
		}

		holder = "cluster " + name + " at " + pin.Server
	}

	for _, name := range slices.Sorted(maps.Keys(p.SSH)) {
		pin := p.SSH[name]
		if pin.Audience != audience || !sameHost(pin.IssuerURL, issuerURL) || self("ssh", name) {
			continue
		}

		if pin.CAURL == destination {
			return ""
		}

		holder = "ssh " + name + " at " + pin.CAURL
	}

	for _, pin := range p.Approvals {
		if access.SameAudience(pin.Audience, audience) && sameHost(pin.IssuerURL, issuerURL) {
			holder = "approvals at " + pin.URL
		}
	}

	return holder
}

func sameHost(a, b string) bool {
	left, leftErr := url.Parse(a)
	right, rightErr := url.Parse(b)

	return leftErr == nil && rightErr == nil && strings.EqualFold(left.Hostname(), right.Hostname())
}

func (p accessPins) empty() bool {
	return len(p.Clusters) == 0 && len(p.SSH) == 0 && len(p.Approvals) == 0
}

func (p accessPins) clone() accessPins {
	return accessPins{Clusters: maps.Clone(p.Clusters), SSH: maps.Clone(p.SSH), Approvals: slices.Clone(p.Approvals)}
}

func (p accessPins) trustFirstList(list []access.Entry) {
	for _, entry := range list {
		for _, cluster := range entry.Kubernetes {
			p.Clusters[cluster.Name] = newClusterPin(entry, cluster)
		}

		if entry.SSH != nil {
			for _, domain := range entry.SSH.Domains {
				p.SSH[strings.ToLower(domain)] = newSSHPin(entry)
			}
		}
	}
}

func (p accessPins) addMissingAudiences(list []access.Entry) {
	for _, entry := range list {
		for _, cluster := range entry.Kubernetes {
			pin := newClusterPin(entry, cluster)
			withoutAudience := pin
			withoutAudience.Audience = ""

			if old, ok := p.Clusters[cluster.Name]; ok && old == withoutAudience {
				p.Clusters[cluster.Name] = pin
			}
		}

		if entry.SSH == nil {
			continue
		}

		pin := newSSHPin(entry)
		withoutAudience := pin
		withoutAudience.Audience = ""

		for name, old := range p.SSH {
			if old == withoutAudience {
				p.SSH[name] = pin
			}
		}
	}
}

func checkClusterDestination(name, server, audience string) error {
	pins, err := readPins(pinsPath())
	if err != nil {
		return err
	}

	pin, ok := pins.Clusters[name]
	if !ok {
		return nil
	}

	fields := [][3]string{{"server", pin.Server, cmp.Or(server, pin.Server)}, {"audience", cmp.Or(pin.Audience, audience), audience}}

	changed := describeChanges("cluster "+name, fields)
	if len(changed) == 0 {
		return nil
	}

	return &pinsChangedError{
		changed: changed,
		rerun:   "panda kube setup --" + acceptChangesFlag,
	}
}

func updatePins(list []access.Entry, rerun string, update func(pinned accessPins, pins *accessPins) pinRefusals) error {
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

	if pins.empty() {
		pins.trustFirstList(list)
	} else {
		pins.addMissingAudiences(list)
	}

	refused := update(pins.clone(), &pins)

	switch {
	case len(refused.moved) > 0:
		return &pinsMovedError{moved: refused.moved, path: path}
	case len(refused.changed) > 0:
		return &pinsChangedError{changed: refused.changed, rerun: rerun}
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
	return "the access list has destinations that differ from the ones panda pinned:\n  " + strings.Join(e.changed, "\n  ") +
		"\ncheck them, then run '" + e.rerun + "' to accept them"
}

type pinsMovedError struct {
	moved []string
	path  string
}

func (e *pinsMovedError) Error() string {
	return "the access list sends tokens somewhere other than the destination panda pinned for them:\n  " + strings.Join(e.moved, "\n  ") +
		"\npanda accepts this only from your own access config; if a destination really moved, remove its old pin from " + e.path
}

func describeMove(what, audience, holder, destination string) string {
	return fmt.Sprintf("%s: audience %s is pinned to %s, and the list sends it to %s", what, audience, holder, destination)
}

func describeNew(what, destinationName, destination, audience, issuerURL, clientID string) string {
	return fmt.Sprintf("%s is new: %s %s, audience %s, issuer %s (client %s)", what, destinationName, destination, orNone(audience), issuerURL, clientID)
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

func orNone(value string) string {
	if value == "" {
		return "none"
	}

	return value
}

func trimURL(issuerURL string) string {
	return strings.TrimRight(strings.TrimSpace(issuerURL), "/")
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
