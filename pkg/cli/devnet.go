package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

var devnetRelayHelp = `The proxy acts as you on the devnet. No devnet cookie or token is needed:
writes need devnet access (granted by the IdP, e.g. the ethPandaOps team);
without it requests run anonymously and only public reads succeed.

Each service has a command for every call in its API spec:
` + devnetServiceCommandsHelp() + `
request reaches any other API path of a service.

Paths are the service's own API routes:
  spamoor    /api/spammers, /api/spammer/{id}, /api/spammer/{id}/start|pause, /api/scenarios
  assertoor  /api/v1/tests, /api/v1/test_runs, /api/v1/test_run/{id}/status,
             /api/v1/test_runs/schedule, /api/v1/test_run/{id}/cancel
  upgradoor  /api/v1/public/hosts, /api/v1/rollouts, /api/v1/hosts/{name}, /api/v1/plan,
             /api/v1/settings, /api/v1/actions/resume|pause|abort|roll|hold|unhold|client-policy

Examples:
  panda devnets services
  panda devnets request glamsterdam-devnet-8 spamoor GET /api/spammers
  panda devnets request glamsterdam-devnet-8 spamoor POST /api/spammer/12/pause
  panda devnets request glamsterdam-devnet-8 assertoor POST /api/v1/test_runs/schedule \
    --data '{"test_id": "deploy-eip8282-contracts"}'
  panda devnets request pq-devnet-2 upgradoor GET /api/v1/rollouts
  panda devnets request pq-devnet-2 upgradoor POST /api/v1/actions/resume \
    --data '{"rollout": "<id from /api/v1/rollouts>", "reason": "roll the memory fix"}'
  panda devnets request pq-devnet-2 upgradoor POST /api/v1/actions/client-policy \
    --data '{"client": "prysm", "kind": "cl", "policy": "auto", "reason": "prysm rolls by itself"}'`

func devnetServiceCommandsHelp() string {
	var b strings.Builder
	for _, svc := range devnet.Services {
		fmt.Fprintf(&b, "  %-36s (panda %s --help)\n", "panda "+svc.Name+" <network> <command>", svc.Name)
	}

	return b.String()
}

var (
	devnetRequestData  string
	devnetRequestQuery []string
)

var devnetServicesCmd = adapt(&cobra.Command{
	Use:   "services",
	Short: "List active devnets running spamoor, assertoor or upgradoor, and whether the proxy relays them",
	Long:  "List active devnets running spamoor, assertoor or upgradoor.\n\n" + devnetRelayHelp,
	Args:  cobra.NoArgs,
}, operations.DevnetListNetworks, func([]string) (operations.DevnetListNetworksArgs, error) {
	return operations.DevnetListNetworksArgs{}, nil
}, printDevnetServices)

var devnetRequestCmd = adapt(&cobra.Command{
	Use:   "request <network> <service> <method> <path>",
	Short: "Call a spamoor, assertoor or upgradoor API path on a devnet through the proxy",
	Long:  "Call a spamoor, assertoor or upgradoor API path on a devnet through the proxy.\n\n" + devnetRelayHelp,
	Args:  cobra.ExactArgs(4),
	ValidArgsFunction: func(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
		switch len(args) {
		case 1:
			return handlers.DevnetServiceNames, cobra.ShellCompDirectiveNoFileComp
		case 2:
			return []string{"GET", "POST", "PUT", "PATCH", "DELETE"}, cobra.ShellCompDirectiveNoFileComp
		default:
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
	},
}, operations.DevnetRequest, func(args []string) (operations.DevnetRequestArgs, error) {
	return devnetRequestArgs(args, devnetRequestData, devnetRequestQuery)
}, printDevnetAnswer)

var devnetTokenCmd = adapt(&cobra.Command{
	Use:   "token <network>",
	Short: "Print your short-lived devnet token, to call the devnet's APIs directly",
	Long: `Print a bearer token the devnet's authenticatoor minted for you, to call any
service it protects (upgradoor, spamoor, assertoor and other devnet tooling)
directly, as Authorization: Bearer <token>. It works on that devnet only, is
short-lived (the devnet sets how long; -o json shows when it expires), and
unlocks what the devnet's grants give you.

Text output is the token alone, so it can be captured; errors go to stderr.
-o json adds the network, the user it was minted for and its expiry.
The token acts as you: keep it out of logs, chats and shell history.

Needs the devnet-token permission on the proxy, which the operators grant.

Examples:
  TOKEN=$(panda devnets token glamsterdam-devnet-8)
  curl -H "Authorization: Bearer $TOKEN" https://upgradoor.glamsterdam-devnet-8.ethpandaops.io/api/v1/rollouts
  panda devnets token glamsterdam-devnet-8 -o json`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeDevnetNetworks(""),
}, operations.DevnetToken, func(args []string) (operations.DevnetTokenArgs, error) {
	return operations.DevnetTokenArgs{Network: args[0]}, nil
}, printDevnetToken)

func init() {
	devnetsCmd.AddCommand(devnetServicesCmd, devnetRequestCmd, devnetTokenCmd)

	devnetRequestCmd.Flags().StringVar(&devnetRequestData, "data", "", "JSON request body")
	devnetRequestCmd.Flags().StringArrayVar(&devnetRequestQuery, "query", nil, "query parameter key=value; repeatable")
}

func printDevnetServices(result operations.DevnetNetworks) error {
	if len(result.Networks) == 0 {
		fmt.Println("No active networks run spamoor, assertoor or upgradoor.")

		return nil
	}

	for _, network := range result.Networks {
		for _, name := range slices.Sorted(maps.Keys(network.Services)) {
			svc := network.Services[name]

			access := "read-only (not relayed for you)"
			if svc.Relayed {
				access = "relayed"
			}

			fmt.Printf("%-28s %-10s %-58s %s\n", network.Name, name, svc.URL, access)
		}
	}

	return nil
}

func devnetRequestArgs(args []string, data string, query []string) (operations.DevnetRequestArgs, error) {
	opArgs := operations.DevnetRequestArgs{Network: args[0], Service: args[1], Method: strings.ToUpper(args[2]), Path: args[3]}

	if data != "" {
		decoder := json.NewDecoder(strings.NewReader(data))
		decoder.UseNumber()

		if err := decoder.Decode(&opArgs.Body); err != nil {
			return opArgs, fmt.Errorf("--data is not valid JSON: %w", err)
		}
	}

	if len(query) > 0 {
		opArgs.Query = make(map[string]any, len(query))

		for _, kv := range query {
			key, value, ok := strings.Cut(kv, "=")
			if !ok || key == "" {
				return opArgs, fmt.Errorf("--query %q must be key=value", kv)
			}

			opArgs.Query[key] = value
		}
	}

	return opArgs, nil
}

func printDevnetToken(minted operations.MintedDevnetToken) error {
	if !handlers.IsBearerToken(minted.Token) {
		return fmt.Errorf("the server answered without a devnet token")
	}

	_, err := fmt.Println(minted.Token)

	return err
}

func printDevnetAnswer(media operations.Media) error {
	body, err := io.ReadAll(media.Body)
	if err != nil {
		return fmt.Errorf("reading the devnet answer: %w", err)
	}

	if strings.Contains(media.ContentType, "application/json") {
		return printJSONBytes(body)
	}

	fmt.Println(string(body))

	return nil
}
