package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

const devnetNetworkLevel = "devnet-network"

func init() {
	for _, svc := range devnet.Services {
		rootCmd.AddCommand(newDevnetServiceCmd(svc))
	}
}

func newDevnetServiceCmd(svc serviceapi.Service) *cobra.Command {
	network := &cobra.Command{
		Use:         "<network>",
		Short:       fmt.Sprintf("Run %s commands on this devnet", svc.Name),
		Hidden:      true,
		Annotations: map[string]string{devnetNetworkLevel: svc.Name},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unknown %s command %q; list them with panda %s --help", svc.Name, args[0], svc.Name)
			}

			return cmd.Help()
		},
	}

	var commands strings.Builder

	for _, op := range svc.Operations {
		cmd := newOperationCmd(devnet.Definition(svc, op), op.Command, op.Table, func(cmd *cobra.Command) map[string]any {
			return map[string]any{serviceapi.NetworkArg: cmd.Parent().Name()}
		})
		if op.Description != "" {
			cmd.Long += "\n\n" + op.Description
		}

		network.AddCommand(cmd)
		fmt.Fprintf(&commands, "  %-30s %s\n", op.Command, op.Summary)
	}

	cmd := &cobra.Command{
		GroupID: groupDirect,
		Use:     svc.Name + " <network> <command>",
		Short:   fmt.Sprintf("Drive %s, the devnet %s, as you", svc.Name, svc.Title),
		Long: fmt.Sprintf(`Drive %[1]s, the devnet %[2]s. The proxy acts as you on the devnet:
writes need the devnet's grants; without them requests run anonymously and
only public reads succeed.

Commands:
%[3]s
List devnets running %[1]s with: panda devnet list-networks
Help for one command:            panda %[1]s <network> <command> --help
Any other API path:              panda devnet request <network> %[1]s <path>`,
			svc.Name, svc.Title, commands.String()),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}

			return listNames(cmd, operations.DevnetListNetworks.ID, nil), cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("name the devnet first: panda %s <network> %s", svc.Name, strings.Join(args, " "))
			}

			return cmd.Help()
		},
	}

	cmd.AddCommand(network)

	return cmd
}

func printBareToken(token *cobra.Command) {
	token.Long += "\n\nText output is the token alone, for TOKEN=$(panda devnet token <network>)."

	printAnswer := token.RunE
	token.RunE = func(cmd *cobra.Command, args []string) error {
		if isJSON() {
			return printAnswer(cmd, args)
		}

		var minted operations.MintedDevnetToken
		if err := callOperation(commandContext(cmd), operations.DevnetToken.ID, operations.DevnetTokenArgs{Network: args[0]}, &minted); err != nil {
			return err
		}

		if !handlers.IsBearerToken(minted.Token) {
			return errors.New("the server answered without a devnet token")
		}

		fmt.Println(minted.Token)

		return nil
	}
}

func bindDevnetNetwork(args []string) {
	if len(args) > 1 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd) {
		args = args[1 : len(args)-1]
	}

	if len(args) > 0 && args[0] == "help" {
		args = args[1:]
	}

	cmd, rest, err := rootCmd.Find(args)
	if err != nil {
		return
	}

	for _, network := range cmd.Commands() {
		if network.Annotations[devnetNetworkLevel] == "" {
			continue
		}

		name := firstPositionalArg(cmd, rest)
		if found, _, _ := network.Find([]string{name}); name != "" && found == network {
			network.Use = name
		}
	}
}

func firstPositionalArg(cmd *cobra.Command, args []string) string {
	flags := cmd.InheritedFlags()

	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch {
		case arg == "--":
			if i+1 < len(args) {
				return args[i+1]
			}

			return ""
		case strings.HasPrefix(arg, "--"):
			if f := flags.Lookup(strings.TrimPrefix(arg, "--")); f != nil && f.NoOptDefVal == "" {
				i++
			}
		case strings.HasPrefix(arg, "-"):
			if f := flags.ShorthandLookup(strings.TrimPrefix(arg, "-")); len(arg) == 2 && f != nil && f.NoOptDefVal == "" {
				i++
			}
		default:
			return arg
		}
	}

	return ""
}
