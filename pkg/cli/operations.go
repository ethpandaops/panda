package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/pkg/operations"
)

type operationGroup struct {
	short   string
	section string
	aliases []string
}

var operationGroups = map[string]operationGroup{
	"benchmarkoor":  {"Query execution-client benchmark results: runs, suites, throughput", groupDirect, nil},
	"block_archive": {"Fetch canonical beacon blocks from the block archive", groupDirect, nil},
	"cbt":           {"Query CBT pipeline status: models, table bounds, coverage", groupDirect, nil},
	"clickhouse":    {"Query ClickHouse databases", groupDirect, nil},
	"datasources":   {"List the datasources you can query", groupDiscovery, nil},
	"devnet":        {"Find devnets with tooling services, and call their APIs", groupDirect, []string{"devnets"}},
	"dora":          {"Query Dora beacon chain explorer", groupDirect, nil},
	"ethnode":       {"Query Ethereum beacon and execution nodes", groupDirect, nil},
	"evm":           {"Create wallets and claim test ETH from faucets", groupDirect, nil},
	"forky":         {"Query Forky fork-choice snapshots", groupDirect, nil},
	"network":       {"List networks and devnets with their forks, clients and endpoints", groupDiscovery, []string{"networks"}},
	"prometheus":    {"Query Prometheus metrics", groupDirect, nil},
	"resources":     {"List and read panda's docs", groupDiscovery, nil},
	"specs":         {"Read consensus-spec constants and documents", groupDiscovery, nil},
	"tracoor":       {"Query Tracoor forensics archives: beacon states, bad blocks/blobs, execution traces", groupDirect, nil},
	"workflows":     {"Start the GitHub Actions workflows you have access to, and check their runs", groupWorkflow, []string{"workflow"}},
}

var operationGroupCmds = map[string]*cobra.Command{}

func init() {
	defs := operations.Declared()
	names := map[string]bool{}

	for _, def := range defs {
		names[def.ID] = true
	}

	for _, def := range defs {
		if def.NoCommand != "" {
			continue
		}

		prefix, name, _ := strings.Cut(def.ID, ".")
		cmd := newOperationCmd(def, kebab(name), nil, nil)

		// get-slot also answers to slot, unless another operation has that name.
		for _, verb := range []string{"get_", "list_"} {
			if short, ok := strings.CutPrefix(name, verb); ok && !names[prefix+"."+short] {
				cmd.Aliases = append(cmd.Aliases, kebab(short))
			}
		}

		switch def.ID {
		case operations.EVMFaucetStatus.ID:
			addFaucetWait(cmd)
		case operations.DevnetToken.ID:
			printBareToken(cmd)
		}

		group := operationGroupCmd(prefix)
		group.AddCommand(cmd)

		if name == "list" {
			group.RunE = func(_ *cobra.Command, args []string) error {
				if len(args) > 0 {
					return unknownOperationCommand(group, args[0])
				}

				return cmd.RunE(cmd, nil)
			}
			group.Flags().AddFlagSet(cmd.Flags())
		}
	}
}

func operationGroupCmd(prefix string) *cobra.Command {
	if cmd, ok := operationGroupCmds[prefix]; ok {
		return cmd
	}

	about := operationGroups[prefix]
	cmd := &cobra.Command{
		GroupID:           about.section,
		Use:               kebab(prefix),
		Aliases:           about.aliases,
		Short:             about.short,
		ValidArgsFunction: noCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return unknownOperationCommand(cmd, args[0])
			}

			return cmd.Help()
		},
	}

	operationGroupCmds[prefix] = cmd
	rootCmd.AddCommand(cmd)

	return cmd
}

func unknownOperationCommand(group *cobra.Command, name string) error {
	names := make([]string, 0, len(group.Commands()))

	for _, cmd := range group.Commands() {
		names = append(names, cmd.Name())
	}

	return fmt.Errorf("%s has no command %q; its commands are %s", group.CommandPath(), name, strings.Join(names, ", "))
}

func kebab(name string) string { return strings.ReplaceAll(name, "_", "-") }

func knownOperations() []operations.Definition {
	return append(operations.Declared(), devnet.Definitions()...)
}

// newOperationCmd builds the command that runs def: positional arguments and
// flags from its Args, except the network when fixed supplies it.
func newOperationCmd(def operations.Definition, name string, table *tableHint, fixed func(*cobra.Command) map[string]any) *cobra.Command {
	var (
		use        = []string{name}
		positional []operations.Arg
		described  strings.Builder
		minArgs    int
		maxArgs    int
	)

	values := map[string]*argValue{}

	cmd := &cobra.Command{Short: def.Summary}

	for _, arg := range def.Args {
		value := &argValue{arg: arg}

		switch {
		case fixed != nil && arg.Name == networkArg:
		case arg.Positional:
			positional = append(positional, arg)
			minArgs++
			maxArgs++

			placeholder := "<" + kebab(arg.Name) + ">"
			if arg.Type == "array" {
				placeholder += "..."
				maxArgs = -1
			}

			use = append(use, placeholder)
			fmt.Fprintf(&described, "  %-18s %s\n", placeholder, value.usage())
		default:
			values[arg.Name] = value

			flag := cmd.Flags().VarPF(value, arg.Flag, "", value.usage())
			if arg.Type == "boolean" {
				flag.NoOptDefVal = "true"
			}

			if arg.Required {
				_ = cmd.MarkFlagRequired(arg.Flag)
			}

			_ = cmd.RegisterFlagCompletionFunc(arg.Flag, completeArg(def, arg))
		}
	}

	cmd.Use = strings.Join(use, " ")
	cmd.Long = def.Summary + "."

	if described.Len() > 0 {
		cmd.Long += "\n\nArguments:\n" + strings.TrimSuffix(described.String(), "\n")
	}

	cmd.Long += "\n\nReturns " + def.Returns + ".\nRuns the operation " + def.ID + "; -o json prints the whole answer."

	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) < minArgs || (maxArgs >= 0 && len(args) > maxArgs) {
			return fmt.Errorf("got %d arguments; usage: %s (details: %s --help)", len(args), cmd.UseLine(), cmd.CommandPath())
		}

		return nil
	}

	cmd.ValidArgsFunction = func(cmd *cobra.Command, args []string, prefix string) ([]string, cobra.ShellCompDirective) {
		if len(args) >= len(positional) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		return completeArg(def, positional[len(args)])(cmd, args, prefix)
	}

	cmd.RunE = func(cmd *cobra.Command, sent []string) error {
		args := map[string]any{}
		if fixed != nil {
			args = fixed(cmd)
		}

		for i, arg := range positional {
			value := &argValue{arg: arg}

			rest := sent[i : i+1]
			if arg.Type == "array" {
				rest = sent[i:]
			}

			for _, raw := range rest {
				if err := value.Set(raw); err != nil {
					return fmt.Errorf("<%s> %w", kebab(arg.Name), err)
				}
			}

			args[arg.Name] = value.value
		}

		for name, value := range values {
			if value.value != nil {
				args[name] = value.value
			}
		}

		return runOperation(commandContext(cmd), def.ID, args, table)
	}

	return cmd
}

// runOperation runs an operation and prints its answer: a link as its bare URL,
// JSON as a table when it holds a list of objects, and any other bytes unchanged.
func runOperation(ctx context.Context, id string, args map[string]any, table *tableHint) error {
	if id == operations.ClickHouseQuery.ID && isJSON() && args["format"] == nil {
		args["format"] = "JSON"
	}

	body, contentType, err := sendOperation(ctx, id, args)
	if err != nil {
		return err
	}

	if mediaType, _, _ := mime.ParseMediaType(contentType); mediaType != "application/json" {
		return writeText(body)
	}

	if !isJSON() && (printLink(id, body) || printJSONTable(body, table)) {
		return nil
	}

	return printJSONBytes(body)
}

func printLink(id string, body []byte) bool {
	_, name, _ := strings.Cut(id, ".")
	if name != "link" && !strings.HasPrefix(name, "link_") && !strings.HasSuffix(name, "_url") {
		return false
	}

	var link struct {
		URL string `json:"url"`
	}

	if json.Unmarshal(body, &link) != nil || link.URL == "" {
		return false
	}

	fmt.Println(printable(link.URL))

	return true
}

func sendOperation(ctx context.Context, id string, args any) ([]byte, string, error) {
	body, err := json.Marshal(map[string]any{"args": args})
	if err != nil {
		return nil, "", fmt.Errorf("encoding %s arguments: %w", id, err)
	}

	data, status, header, err := serverDo(ctx, http.MethodPost, "/api/v2/operations/"+id, bytes.NewReader(body), nil,
		map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return nil, "", err
	}

	if status < 200 || status >= 300 {
		return nil, "", decodeAPIError(status, data)
	}

	return data, header.Get("Content-Type"), nil
}

// callOperation decodes an operation's JSON answer into result.
func callOperation(ctx context.Context, id string, args, result any) error {
	data, _, err := sendOperation(ctx, id, args)
	if err != nil {
		return err
	}

	if err := json.Unmarshal(data, result); err != nil {
		return fmt.Errorf("decoding the answer of %s: %w", id, err)
	}

	return nil
}

func readResource(ctx context.Context, uri string) (string, error) {
	data, _, err := sendOperation(ctx, operations.ResourcesRead.ID, operations.ResourcesReadArgs{URI: uri})

	return string(data), err
}
