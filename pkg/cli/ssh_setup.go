package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/configpath"
)

var sshSetupNoBrowser bool

var sshSetupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Let ssh, scp and rsync reach the hosts in the access list",
	Long: `'panda login' runs this after signing in; run it to bring the SSH config up
to date without signing in again.

Write panda's SSH config for the SSH domains in the access list to
ssh_config in panda's config directory (~/.config/panda/ssh_config), and add
one line to the top of ~/.ssh/config that includes it. panda changes nothing
else in ~/.ssh/config.

For every domain, the config logs in as the access list's ssh user, runs
'panda ssh cert' before connecting so the host's certificate is fresh, and
reaches hosts through 'panda ssh proxy', which goes through the jump host.

panda also signs you in, unless it holds a sign-in or you set a subject token
command, so ssh doesn't have to. It writes nothing when the access list has no
SSH domains, and running it again changes nothing.`,
	Args: noArgs,
	RunE: runSSHSetup,
}

func init() {
	sshCmd.AddCommand(sshSetupCmd)

	sshSetupCmd.Flags().BoolVar(&sshSetupNoBrowser, "no-browser", false, "print the sign-in URL without opening a browser")
}

func runSSHSetup(cmd *cobra.Command, _ []string) error {
	ctx := commandContext(cmd)

	entries, err := loadAccessList(ctx, cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	if len(sshEntries(entries)) == 0 {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "The access list has no SSH domains; nothing to set up.")

		return nil
	}

	return syncSSH(ctx, entries, !sshSetupNoBrowser, cmd.OutOrStdout(), cmd.ErrOrStderr())
}

func sshEntries(entries []access.Entry) []access.Entry {
	var withSSH []access.Entry

	for _, entry := range entries {
		if entry.SSH != nil && len(entry.SSH.Domains) > 0 {
			withSSH = append(withSSH, entry)
		}
	}

	return withSSH
}

func syncSSH(ctx context.Context, entries []access.Entry, openBrowser bool, stdout, stderr io.Writer) error {
	entries = sshEntries(entries)

	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("finding home directory: %w", err)
	}

	configPath := filepath.Join(configpath.DefaultConfigDir(), "ssh_config")

	rendered, err := renderSSHConfig(entries, pandaCommand(), sshKnownHostsPath())
	if err != nil {
		return err
	}

	wroteConfig, err := writeFileIfChanged(configPath, rendered)
	if err != nil {
		return fmt.Errorf("writing %s: %w", configPath, err)
	}

	userConfig := filepath.Join(home, ".ssh", "config")

	addedInclude, err := includeSSHConfig(userConfig, configPath, home, stderr)
	if err != nil {
		return err
	}

	var domains []string
	for _, entry := range entries {
		domains = append(domains, entry.SSH.Domains...)
	}

	switch {
	case wroteConfig || addedInclude:
		_, _ = fmt.Fprintf(stdout, "Set up ssh for hosts in %s: %s includes %s.\n", strings.Join(domains, ", "), userConfig, configPath)
	default:
		_, _ = fmt.Fprintf(stdout, "ssh is already set up for hosts in %s.\n", strings.Join(domains, ", "))
	}

	signedIn := make(map[string]bool)

	for _, entry := range entries {
		s := entrySession(entry, os.Getenv(subjectTokenCommandEnv), stderr, openBrowser)

		key := s.issuer + "\n" + s.clientID
		if s.subjectCommand != "" || signedIn[key] {
			continue
		}

		if _, _, err := s.SubjectToken(ctx); err != nil {
			return fmt.Errorf("signing in at %s: %w", s.issuer, err)
		}

		signedIn[key] = true
	}

	_, _ = fmt.Fprintf(stdout, "Try: ssh HOST.%s, or panda ssh HOST.%s where ssh isn't installed\n", domains[0], domains[0])

	return nil
}

func renderSSHConfig(entries []access.Entry, command, knownHosts string) ([]byte, error) {
	var buf bytes.Buffer

	buf.WriteString("# Written by panda ('panda login', 'panda ssh setup'), which replaces this file.\n" +
		"# Put your own settings in ~/.ssh/config.\n")

	panda := sshConfigEscape(shellQuote(command))

	for _, entry := range entries {
		dir, err := sshCertDir(entry.SSH.CAURL)
		if err != nil {
			return nil, err
		}

		hostPatterns := make([]string, 0, len(entry.SSH.Domains))
		for _, domain := range entry.SSH.Domains {
			hostPatterns = append(hostPatterns, "*."+domain)
		}

		_, _ = fmt.Fprintf(&buf, "\nHost %s\n", strings.Join(hostPatterns, " "))

		if entry.SSH.User != "" {
			_, _ = fmt.Fprintf(&buf, "  User %s\n", entry.SSH.User)
		}

		_, _ = fmt.Fprintf(&buf, "  IdentityFile %s\n", sshConfigPathArg(filepath.Join(dir, "id_ed25519")))
		_, _ = fmt.Fprintf(&buf, "  CertificateFile %s\n", sshConfigQuote(sshConfigEscape(dir)+"/%r@%h-cert.pub"))
		buf.WriteString("  IdentitiesOnly yes\n")
		_, _ = fmt.Fprintf(&buf, "  UserKnownHostsFile %s\n", sshConfigPathArg(knownHosts))
		buf.WriteString("  StrictHostKeyChecking accept-new\n")

		if entry.SSH.Jump != "" {
			_, _ = fmt.Fprintf(&buf, "  ProxyCommand %s ssh proxy %%r@%%h %%p\n", panda)
		}

		_, _ = fmt.Fprintf(&buf, "\nMatch host %s exec \"%s ssh cert %%r@%%h\"\n", strings.Join(hostPatterns, ","), panda)
	}

	return buf.Bytes(), nil
}

// includeSSHConfig puts the Include first because ssh keeps the first value
// it reads for each setting, and warns about one inside a Host or Match block
// because ssh reads that only for those hosts.
func includeSSHConfig(userConfig, path, home string, warn io.Writer) (bool, error) {
	data, err := os.ReadFile(userConfig)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("reading %s: %w", userConfig, err)
	}

	topLevel := true

	for i, line := range strings.Split(string(data), "\n") {
		keyword, args := sshConfigLine(line)

		switch keyword {
		case "host", "match":
			topLevel = false
		case "include":
			for _, arg := range args {
				if expandHome(arg, home) != path {
					continue
				}

				if !topLevel {
					_, _ = fmt.Fprintf(warn, "%s includes %s inside a Host or Match block on line %d, so ssh reads it only for those hosts. "+
						"Move that line to the top of the file.\n", userConfig, path, i+1)
				}

				return false, nil
			}
		}
	}

	include := "Include " + sshConfigQuote(tildePath(path, home)) + "\n"
	if len(data) > 0 {
		include += "\n"
	}

	if err := os.MkdirAll(filepath.Dir(userConfig), 0o700); err != nil {
		return false, fmt.Errorf("creating %s: %w", filepath.Dir(userConfig), err)
	}

	target := userConfig
	if resolved, err := filepath.EvalSymlinks(userConfig); err == nil {
		target = resolved
	}

	mode := os.FileMode(0o600)
	if info, err := os.Stat(target); err == nil {
		mode = info.Mode().Perm()
	}

	if err := writeFileAtomic(target, append([]byte(include), data...)); err != nil {
		return false, fmt.Errorf("adding the Include line to %s: %w; add this line to its top yourself:\n  %s",
			userConfig, err, strings.TrimSpace(include))
	}

	if err := os.Chmod(target, mode); err != nil {
		return false, err
	}

	return true, nil
}

func sshConfigLine(line string) (string, []string) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", nil
	}

	end := strings.IndexAny(line, " \t=")
	if end < 0 {
		return strings.ToLower(line), nil
	}

	keyword := strings.ToLower(line[:end])
	rest := strings.TrimLeft(line[end:], " \t")
	rest = strings.TrimLeft(strings.TrimPrefix(rest, "="), " \t")

	var (
		args    []string
		current strings.Builder
		quoted  bool
	)

	for _, r := range rest {
		switch {
		case r == '"':
			quoted = !quoted
		case (r == ' ' || r == '\t') && !quoted:
			if current.Len() > 0 {
				args = append(args, current.String())
				current.Reset()
			}
		default:
			current.WriteRune(r)
		}
	}

	if current.Len() > 0 {
		args = append(args, current.String())
	}

	return keyword, args
}

func expandHome(path, home string) string {
	if path == "~" {
		return home
	}

	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, rest)
	}

	return filepath.Clean(path)
}

func tildePath(path, home string) string {
	if rel, err := filepath.Rel(home, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return "~/" + filepath.ToSlash(rel)
	}

	return path
}

// sshConfigPathArg escapes % for keywords where ssh expands % tokens.
func sshConfigPathArg(path string) string {
	return sshConfigQuote(sshConfigEscape(path))
}

func sshConfigEscape(value string) string {
	return strings.ReplaceAll(value, "%", "%%")
}

func sshConfigQuote(value string) string {
	if strings.ContainsAny(value, " \t") {
		return `"` + value + `"`
	}

	return value
}

func shellQuote(value string) string {
	if value != "" && strings.Trim(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-+:@") == "" {
		return value
	}

	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func writeFileIfChanged(path string, data []byte) (bool, error) {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return false, nil
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}

	return true, writeFileAtomic(path, data)
}
