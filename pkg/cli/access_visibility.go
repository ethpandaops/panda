package cli

import (
	"strings"

	"github.com/spf13/cobra"
)

// configureAccessCommandVisibility hides the Kubernetes, SSH and approvals
// commands from help and shell completions unless access is configured locally or pinned from
// a proxy sign-in. Direct invocations ('panda kube setup', 'panda kube token',
// 'panda kubectl', 'panda ssh', 'panda access') keep working either way.
func configureAccessCommandVisibility(args []string) {
	configPath := configFlagFromArgs(args)
	if configPath == "" {
		configPath = cfgFile
	}

	showKube, showSSH, showApprovals := configuredAccessTargets(configPath)
	kubeCmd.Hidden = !showKube
	kubectlCmd.Hidden = !showKube
	sshCmd.Hidden = !showSSH
	accessCmd.Hidden = !showApprovals
}

func configuredAccessTargets(configPath string) (showKube, showSSH, showApprovals bool) {
	if entries, err := localAccessAt(configPath); err == nil {
		for _, entry := range entries {
			hasKube := len(entry.Kubernetes) > 0
			hasSSH := entry.SSH != nil
			hasApprovals := entry.Approvals != nil

			if hasKube {
				showKube = true
			}

			if hasSSH {
				showSSH = true
			}

			if hasApprovals {
				showApprovals = true
			}

			// A bare local access entry (for example an issuer + subject token
			// command whose targets come from the proxy) enables both surfaces.
			if !hasKube && !hasSSH && !hasApprovals {
				showKube = true
				showSSH = true
			}
		}
	}

	if pins, err := readPins(pinsPath()); err == nil {
		if len(pins.Clusters) > 0 {
			showKube = true
		}

		if len(pins.SSH) > 0 {
			showSSH = true
		}

		if len(pins.Approvals) > 0 {
			showApprovals = true
		}
	}

	return showKube, showSSH, showApprovals
}

func configFlagFromArgs(args []string) string {
	if len(args) > 1 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd) {
		args = args[1 : len(args)-1]
	}

	var path string

	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch {
		case arg == "--":
			return path
		case arg == "--config" && i+1 < len(args):
			i++
			path = args[i]
		case strings.HasPrefix(arg, "--config="):
			path = strings.TrimPrefix(arg, "--config=")
		}
	}

	return path
}
