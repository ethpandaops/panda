package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/configpath"
)

var (
	sshSetupConfig        string
	sshSetupAcceptChanges bool
)

var sshSetupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Let plain ssh, scp and rsync reach the hosts in the access list",
	Long: `Write panda's ssh config for the SSH domains in the access list, and make
ssh read it first, so plain ssh, scp and rsync to HOST.DOMAIN get a
certificate from 'panda ssh cert' before they connect.

panda writes ssh_config in its config directory, and makes "Include" of that
file the first line of --ssh-config, because ssh keeps the first value it
reads for each option. Nothing else in that file changes. Run setup again
after the access list changes.

panda prints every destination of the entries with SSH settings, and pins each
SSH domain's issuer, client, CA and jump host the first time it sees the
domain. It refuses a served list that changes them, and so do 'panda ssh' and
'panda ssh cert', until you run setup with --accept-changes.`,
	Args: noArgs,
	RunE: runSSHSetup,
}

func init() {
	sshCmd.AddCommand(sshSetupCmd)

	sshSetupCmd.Flags().StringVar(&sshSetupConfig, "ssh-config", "", "ssh config to include panda's from (default: ~/.ssh/config)")
	sshSetupCmd.Flags().BoolVar(&sshSetupAcceptChanges, acceptChangesFlag, false, "accept served destinations that differ from the ones panda pinned")
}

func runSSHSetup(cmd *cobra.Command, _ []string) error {
	stdout := cmd.OutOrStdout()

	entries, local, err := loadAccessList(commandContext(cmd), cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	rendered, patterns, err := renderSSHConfig(entries, pandaCommand())
	if err != nil {
		return err
	}

	if len(patterns) == 0 {
		return errors.New("no access entry has SSH settings: sign in with 'panda auth login' so the proxy can list them, " +
			"or add an ssh block to the access section of config.user.yaml")
	}

	var withSSH []access.Entry

	for _, entry := range entries {
		if entry.SSH != nil && len(entry.SSH.Domains) > 0 {
			withSSH = append(withSSH, entry)
		}
	}

	printDestinations(stdout, withSSH)

	if err := pinSSHDomains(withSSH, "", localDestinationsOf(local), sshSetupAcceptChanges, "panda ssh setup --"+acceptChangesFlag); err != nil {
		return err
	}

	pandaConfig := filepath.Join(configpath.DefaultConfigDir(), "ssh_config")

	changed, err := writeFileIfChanged(pandaConfig, rendered)
	if err != nil {
		return fmt.Errorf("writing %s: %w", pandaConfig, err)
	}

	if changed {
		_, _ = fmt.Fprintf(stdout, "Wrote %s for %s\n", pandaConfig, strings.Join(patterns, ", "))
	} else {
		_, _ = fmt.Fprintf(stdout, "%s is up to date for %s\n", pandaConfig, strings.Join(patterns, ", "))
	}

	userConfig := sshSetupConfig
	if userConfig == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("finding your ssh config: %w", err)
		}

		userConfig = filepath.Join(home, ".ssh", "config")
	}

	if changed, err = includeFirst(userConfig, pandaConfig); err != nil {
		return fmt.Errorf("including panda's ssh config in %s: %w", userConfig, err)
	}

	if changed {
		_, _ = fmt.Fprintf(stdout, "Included it on the first line of %s\n", userConfig)
	} else {
		_, _ = fmt.Fprintf(stdout, "%s already includes it first\n", userConfig)
	}

	_, _ = fmt.Fprintf(stdout, "Try: ssh %s\n", strings.Replace(patterns[0], "*", "HOST", 1))

	return nil
}

func renderSSHConfig(entries []access.Entry, panda string) (string, []string, error) {
	certCommand := shellQuote(panda)
	if cfgFile != "" {
		abs, err := filepath.Abs(cfgFile)
		if err != nil {
			return "", nil, err
		}

		certCommand += " --config " + shellQuote(abs)
	}

	certCommand += " ssh cert -- '%r@%h'"

	var (
		b        strings.Builder
		patterns []string
	)

	b.WriteString("# Written by 'panda ssh setup', which replaces this file when it runs again.\n")

	for _, entry := range entries {
		if entry.SSH == nil || len(entry.SSH.Domains) == 0 {
			continue
		}

		dir, err := sshCacheDir(entry.SSH.CAURL)
		if err != nil {
			return "", nil, err
		}

		files := sshFiles{
			key:            filepath.Join(dir, "%r@%h"),
			cert:           filepath.Join(dir, "%r@%h-cert.pub"),
			knownHosts:     sshKnownHostsPath(),
			jumpKnownHosts: filepath.Join(dir, "jump_known_hosts"),
		}

		if entry.SSH.Jump != "" && entry.SSH.JumpHostKey == "" {
			return "", nil, fmt.Errorf("the access entry for %s has no ssh.jump_host_key, so panda can't check the jump host %s",
				strings.Join(entry.SSH.Domains, ", "), entry.SSH.Jump)
		}

		var entryPatterns []string
		for _, domain := range entry.SSH.Domains {
			entryPatterns = append(entryPatterns, "*."+strings.ToLower(domain))
		}

		patterns = append(patterns, entryPatterns...)

		b.WriteString("\n")

		if entry.SSH.User != "" {
			fmt.Fprintf(&b, "Host %s\n  User %s\n", strings.Join(entryPatterns, " "), entry.SSH.User)
		}

		fmt.Fprintf(&b, "Match host \"%s\" exec \"%s\"\n", strings.Join(entryPatterns, ","), certCommand)
		fmt.Fprintf(&b, "  IdentityFile %s\n", sshQuote(files.key))
		fmt.Fprintf(&b, "  CertificateFile %s\n", sshQuote(files.cert))
		b.WriteString("  IdentitiesOnly yes\n")
		b.WriteString("  StrictHostKeyChecking accept-new\n")
		fmt.Fprintf(&b, "  UserKnownHostsFile %s\n", sshQuote(files.knownHosts))

		if entry.SSH.Jump != "" {
			fmt.Fprintf(&b, "  ProxyCommand %s\n", proxyCommand(entry.SSH.Jump, files))
		}
	}

	return b.String(), patterns, nil
}

func includeFirst(path, include string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}

	line := "Include " + sshQuote(include)
	updated := line + "\n"

	for _, existing := range strings.SplitAfter(string(data), "\n") {
		if strings.TrimSpace(existing) != line {
			updated += existing
		}
	}

	if updated == string(data) {
		return false, nil
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}

	target := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
	}

	return true, writeFileAtomic(target, []byte(updated))
}

func writeFileIfChanged(path, content string) (bool, error) {
	if current, err := os.ReadFile(path); err == nil && string(current) == content {
		return false, nil
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}

	return true, writeFileAtomic(path, []byte(content))
}
