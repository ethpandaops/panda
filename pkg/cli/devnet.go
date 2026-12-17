package cli

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

// The relay commands live under the existing `devnets` command (pkg/cli/
// networks.go) rather than a new top-level `devnet`, which that command
// already claims as an alias.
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

var devnetServicesCmd = &cobra.Command{
	Use:   "services",
	Short: "List active devnets running spamoor, assertoor or upgradoor, and whether the proxy relays them",
	Long:  "List active devnets running spamoor, assertoor or upgradoor.\n\n" + devnetRelayHelp,
	Args:  cobra.NoArgs,
	RunE:  runDevnetServices,
}

var devnetRequestCmd = &cobra.Command{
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
	RunE: runDevnetRequest,
}

var devnetTokenCmd = &cobra.Command{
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
	ValidArgsFunction: completeOperationNetworkNames("devnet.list_networks"),
	RunE:              runDevnetToken,
}

func init() {
	devnetsCmd.AddCommand(devnetServicesCmd, devnetRequestCmd, devnetTokenCmd)

	devnetRequestCmd.Flags().StringVar(&devnetRequestData, "data", "", "JSON request body")
	devnetRequestCmd.Flags().StringArrayVar(&devnetRequestQuery, "query", nil, "query parameter key=value; repeatable")
}

func runDevnetServices(cmd *cobra.Command, _ []string) error {
	response, err := runServerOperation(cmd, "devnet.list_networks", nil)
	if err != nil {
		return err
	}

	if isJSON() {
		return printJSON(response.Data)
	}

	var payload struct {
		Networks []struct {
			Name  string `json:"name"`
			Extra struct {
				Services map[string]struct {
					URL     string `json:"url"`
					Relayed bool   `json:"relayed"`
				} `json:"services"`
			} `json:"extra"`
		} `json:"networks"`
	}

	data, err := json.Marshal(response.Data)
	if err != nil {
		return fmt.Errorf("encoding response: %w", err)
	}

	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("decoding devnet networks: %w", err)
	}

	if len(payload.Networks) == 0 {
		fmt.Println("No active networks run spamoor, assertoor or upgradoor.")

		return nil
	}

	for _, network := range payload.Networks {
		names := make([]string, 0, len(network.Extra.Services))
		for name := range network.Extra.Services {
			names = append(names, name)
		}

		sort.Strings(names)

		for _, name := range names {
			svc := network.Extra.Services[name]

			access := "read-only (not relayed for you)"
			if svc.Relayed {
				access = "relayed"
			}

			fmt.Printf("%-28s %-10s %-58s %s\n", network.Name, name, svc.URL, access)
		}
	}

	return nil
}

// devnetRequestArgs builds the devnet.request operation args from CLI input.
func devnetRequestArgs(args []string, data string, query []string) (map[string]any, error) {
	opArgs := map[string]any{
		"network": args[0],
		"service": args[1],
		"method":  strings.ToUpper(args[2]),
		"path":    args[3],
	}

	if data != "" {
		var body any
		if err := json.Unmarshal([]byte(data), &body); err != nil {
			return nil, fmt.Errorf("--data is not valid JSON: %w", err)
		}

		opArgs["body"] = body
	}

	if len(query) > 0 {
		params := make(map[string]any, len(query))
		for _, kv := range query {
			key, value, ok := strings.Cut(kv, "=")
			if !ok || key == "" {
				return nil, fmt.Errorf("--query %q must be key=value", kv)
			}

			params[key] = value
		}

		opArgs["query"] = params
	}

	return opArgs, nil
}

type devnetToken struct {
	Network   string `json:"network"`
	Token     string `json:"token"`
	User      string `json:"user"`
	ExpiresAt string `json:"expires_at"`
}

func runDevnetToken(cmd *cobra.Command, args []string) error {
	response, err := runServerOperation(cmd, "devnet.token", map[string]any{"network": args[0]})
	if err != nil {
		return err
	}

	data, err := json.Marshal(response.Data)
	if err != nil {
		return fmt.Errorf("encoding response: %w", err)
	}

	var minted devnetToken
	if err := json.Unmarshal(data, &minted); err != nil || !handlers.IsBearerToken(minted.Token) {
		return fmt.Errorf("the server answered without a devnet token")
	}

	out := minted.Token
	if isJSON() {
		encoded, err := json.MarshalIndent(minted, "", "  ")
		if err != nil {
			return fmt.Errorf("encoding devnet token: %w", err)
		}

		out = string(encoded)
	}

	_, err = fmt.Println(out)

	return err
}

func runDevnetRequest(cmd *cobra.Command, args []string) error {
	opArgs, err := devnetRequestArgs(args, devnetRequestData, devnetRequestQuery)
	if err != nil {
		return err
	}

	response, err := runServerOperationRaw(cmd, "devnet.request", opArgs)
	if err != nil {
		return err
	}

	if strings.Contains(response.ContentType, "application/json") {
		return printJSONBytes(response.Body)
	}

	fmt.Println(string(response.Body))

	return nil
}
