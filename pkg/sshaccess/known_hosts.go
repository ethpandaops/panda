package sshaccess

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// SystemKnownHosts are the machine's own known hosts files, which are read and
// never written.
var SystemKnownHosts = []string{"/etc/ssh/ssh_known_hosts", "/etc/ssh/ssh_known_hosts2"}

// KnownHosts records each host's key at Path the first time it is seen, tells
// Notify, and refuses another key after that.
type KnownHosts struct {
	Path   string
	Notify io.Writer
}

func (k KnownHosts) callback(address string) (ssh.HostKeyCallback, []string, error) {
	if err := os.MkdirAll(filepath.Dir(k.Path), 0o700); err != nil {
		return nil, nil, err
	}

	f, err := os.OpenFile(k.Path, os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("opening known hosts: %w", err)
	}

	_ = f.Close()

	files := []string{k.Path}

	for _, global := range SystemKnownHosts {
		if f, err := os.Open(global); err == nil {
			_ = f.Close()
			files = append(files, global)
		}
	}

	check, err := knownhosts.New(files...)
	if err != nil {
		return nil, nil, fmt.Errorf("reading known hosts: %w", err)
	}

	authorities := authorityLines(files)

	var (
		keys      []ssh.PublicKey
		certified bool
	)

	for _, known := range knownKeys(check, address) {
		if authorities[fileLine(known)] {
			certified = true
		} else {
			keys = append(keys, known.Key)
		}
	}

	return k.acceptNew(check, authorities), hostKeyAlgorithms(keys, certified), nil
}

func (k KnownHosts) acceptNew(check ssh.HostKeyCallback, authorities map[string]bool) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := check(hostname, remote, key)
		host := knownhosts.Normalize(hostname)

		var keyErr *knownhosts.KeyError
		if !errors.As(err, &keyErr) {
			if _, ok := key.(*ssh.Certificate); ok && err != nil {
				return fmt.Errorf("%s presented a host certificate that its @cert-authority lines don't accept: %w", host, err)
			}

			return err
		}

		want := slices.DeleteFunc(keyErr.Want, func(known knownhosts.KnownKey) bool { return authorities[fileLine(known)] })
		if len(want) > 0 {
			return fmt.Errorf("%s presented host key %s, which doesn't match the one in %s. If the host was rebuilt, remove it with: ssh-keygen -R '%s' -f '%s'",
				host, ssh.FingerprintSHA256(key), want[0].Filename, host, want[0].Filename)
		}

		f, err := os.OpenFile(k.Path, os.O_APPEND|os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return fmt.Errorf("saving host key: %w", err)
		}

		line := knownhosts.Line([]string{host}, key) + "\n"
		if info, statErr := f.Stat(); statErr == nil && info.Size() > 0 {
			last := make([]byte, 1)
			if _, err := f.ReadAt(last, info.Size()-1); err == nil && last[0] != '\n' {
				line = "\n" + line
			}
		}

		_, err = f.WriteString(line)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}

		if err != nil {
			return fmt.Errorf("saving host key: %w", err)
		}

		_, _ = fmt.Fprintf(k.Notify, "Added %s's host key %s to %s.\n", host, ssh.FingerprintSHA256(key), k.Path)

		return nil
	}
}

// knownKeys checks a key no host has, because knownhosts has no lookup and
// lists the expected keys only in its mismatch error. The list includes the
// @cert-authority lines that match the host.
func knownKeys(check ssh.HostKeyCallback, address string) []knownhosts.KnownKey {
	probe, err := ssh.NewPublicKey(ed25519.PublicKey(make([]byte, ed25519.PublicKeySize)))
	if err != nil {
		return nil
	}

	var keyErr *knownhosts.KeyError
	if !errors.As(check(address, &net.TCPAddr{IP: net.IPv4zero}, probe), &keyErr) {
		return nil
	}

	return keyErr.Want
}

// authorityLines finds the @cert-authority lines, which knownhosts reports
// among a host's keys without marking them.
func authorityLines(files []string) map[string]bool {
	authorities := make(map[string]bool)

	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}

		for i, line := range strings.Split(string(data), "\n") {
			if fields := strings.Fields(line); len(fields) > 0 && fields[0] == "@cert-authority" {
				authorities[fileLine(knownhosts.KnownKey{Filename: file, Line: i + 1})] = true
			}
		}
	}

	return authorities
}

func fileLine(known knownhosts.KnownKey) string {
	return fmt.Sprintf("%s:%d", known.Filename, known.Line)
}

// hostKeyAlgorithms makes a server with several host keys send one that can
// be checked, since it sends the client's first choice. It asks for a host
// certificate first only when a @cert-authority line covers the host. With no
// key known otherwise it asks for a plain key in OpenSSH's order, because
// x/crypto prefers host certificates, which panda can't check without a CA,
// and ranks ed25519 last.
func hostKeyAlgorithms(keys []ssh.PublicKey, certified bool) []string {
	var algorithms []string

	if certified {
		algorithms = append(algorithms,
			ssh.CertAlgoED25519v01,
			ssh.CertAlgoECDSA256v01, ssh.CertAlgoECDSA384v01, ssh.CertAlgoECDSA521v01,
			ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSASHA256v01,
		)
	}

	if len(keys) == 0 {
		return append(algorithms,
			ssh.KeyAlgoED25519,
			ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
			ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
		)
	}

	for _, key := range keys {
		if key.Type() == ssh.KeyAlgoRSA {
			algorithms = append(algorithms, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
		} else {
			algorithms = append(algorithms, key.Type())
		}
	}

	return algorithms
}
