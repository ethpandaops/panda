package cli

import (
	"os"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/kubectl"
)

var kubectlCmd = &cobra.Command{
	GroupID: groupSetup,
	Use:     "kubectl [args...]",
	Short:   "Run kubectl 1.31 or newer, downloading it when yours is older",
	Hidden:  true,
	Long: `Run kubectl with your arguments, unchanged.

panda runs the kubectl on your PATH when it is 1.31 or newer, the first
release that runs exec, attach, cp and port-forward over WebSockets, which
proxies in front of API servers let through. Otherwise it downloads kubectl
` + kubectl.Version + ` once, checks it against the SHA-256 built into panda, and keeps
it in the panda/bin folder of your cache directory (~/.cache on Linux).

kubectl reads the kubeconfig 'panda kube setup' writes, so its contexts get
their tokens from 'panda kube token'.`,
	DisableFlagParsing: true,
	RunE:               runKubectl,
}

func init() {
	rootCmd.AddCommand(kubectlCmd)
}

func runKubectl(cmd *cobra.Command, args []string) error {
	path, err := kubectl.Binary(commandContext(cmd), cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	return syscall.Exec(path, append([]string{"kubectl"}, args...), os.Environ())
}
