package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
	"github.com/ethpandaops/panda/pkg/operations"
)

const devnetNetworkLevel = "devnet-network"

func init() {
	generated := map[string]operations.Definition{}
	for _, op := range devnet.Operations() {
		generated[op.ID] = op.Definition
	}

	for _, svc := range devnet.Services {
		rootCmd.AddCommand(newDevnetServiceCmd(svc, generated))
	}
}

func newDevnetServiceCmd(svc serviceapi.Service, generated map[string]operations.Definition) *cobra.Command {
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
		cmd := newDevnetOperationCmd(svc, op)
		covers(cmd, generated[op.ID])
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
List devnets running %[1]s with: panda devnets services
Help for one command:            panda %[1]s <network> <command> --help
Any other API path:              panda devnets request <network> %[1]s <method> <path>`,
			svc.Name, svc.Title, commands.String()),
		ValidArgsFunction: completeDevnetNetworks(svc.Name),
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

func newDevnetOperationCmd(svc serviceapi.Service, op serviceapi.Operation) *cobra.Command {
	use := []string{op.Command}
	positional := 0

	for _, p := range op.Params {
		if p.In == serviceapi.InPath {
			use = append(use, "<"+strings.ReplaceAll(p.Name, "_", "-")+">")
			positional++
		}
	}

	long := op.Summary + "."
	if op.Description != "" {
		long += "\n\n" + op.Description
	}

	cmd := &cobra.Command{
		Use:               strings.Join(use, " "),
		Short:             op.Summary,
		Long:              long,
		Example:           "  " + op.Usage(svc.Name),
		Args:              cobra.ExactArgs(positional),
		ValidArgsFunction: noCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDevnetOperation(cmd, op, args)
		},
	}

	for _, p := range op.Params {
		if p.In == serviceapi.InPath {
			continue
		}

		addDevnetParamFlag(cmd, p)
	}

	return cmd
}

func addDevnetParamFlag(cmd *cobra.Command, p serviceapi.Param) {
	name, usage := p.Flag(), p.Description

	switch {
	case p.Type == "integer":
		cmd.Flags().Int64(name, 0, usage)
	case p.Type == "number":
		cmd.Flags().Float64(name, 0, usage)
	case p.Type == "boolean":
		cmd.Flags().Bool(name, false, usage)
	case p.Type == "array" && slices.Contains([]string{"string", "integer", "number", "boolean"}, p.Items):
		cmd.Flags().StringArray(name, nil, strings.TrimSpace(usage+" (repeatable)"))
	case p.Type == "string":
		cmd.Flags().String(name, "", usage)
	default:
		cmd.Flags().String(name, "", strings.TrimSpace(usage+" (JSON)"))
	}

	if values := slices.DeleteFunc(slices.Clone(p.Enum), func(v string) bool { return v == "" }); len(values) > 0 {
		_ = cmd.RegisterFlagCompletionFunc(name, cobra.FixedCompletions(values, cobra.ShellCompDirectiveNoFileComp))
	}

	if p.Required {
		_ = cmd.MarkFlagRequired(name)
	}
}

func devnetOperationArgs(cmd *cobra.Command, op serviceapi.Operation, args []string) (map[string]any, error) {
	opArgs := map[string]any{serviceapi.NetworkArg: cmd.Parent().Name()}
	flags := cmd.Flags()
	positional := 0

	for _, p := range op.Params {
		if p.In == serviceapi.InPath {
			value, err := devnetPathValue(p, args[positional])
			if err != nil {
				return nil, err
			}

			opArgs[p.Name] = value
			positional++

			continue
		}

		name := p.Flag()
		if !flags.Changed(name) {
			continue
		}

		var (
			value any
			err   error
		)

		switch flags.Lookup(name).Value.Type() {
		case "int64":
			value, err = flags.GetInt64(name)
		case "float64":
			value, err = flags.GetFloat64(name)
		case "bool":
			value, err = flags.GetBool(name)
		case "stringArray":
			value, err = flags.GetStringArray(name)
		default:
			value, err = devnetStringFlag(flags.Lookup(name).Value.String(), p)
		}

		if err != nil {
			return nil, fmt.Errorf("--%s: %w", name, err)
		}

		opArgs[p.Name] = value
	}

	return opArgs, nil
}

func devnetStringFlag(raw string, p serviceapi.Param) (any, error) {
	if p.Type == "string" {
		return raw, nil
	}

	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		if p.Type == "any" {
			return raw, nil
		}

		return nil, fmt.Errorf("must be JSON: %w", err)
	}

	return value, nil
}

func runDevnetOperation(cmd *cobra.Command, op serviceapi.Operation, args []string) error {
	opArgs, err := devnetOperationArgs(cmd, op, args)
	if err != nil {
		return err
	}

	response, err := runServerOperationRaw(cmd, op.ID, opArgs)
	if err != nil {
		return err
	}

	if !strings.Contains(response.ContentType, "json") {
		fmt.Println(string(response.Body))

		return nil
	}

	if !isJSON() && op.Table != nil && printDevnetTable(*op.Table, response.Body) {
		return nil
	}

	return printJSONBytes(response.Body)
}

func printDevnetTable(table serviceapi.Table, body []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()

	var node any
	if err := decoder.Decode(&node); err != nil {
		return false
	}

	for _, key := range table.Rows {
		object, ok := node.(map[string]any)
		if !ok {
			return false
		}

		node = object[key]
	}

	items, ok := node.([]any)
	if !ok {
		return false
	}

	if len(items) == 0 {
		fmt.Println("No results.")

		return true
	}

	headers := make([]string, len(table.Columns))
	for i, column := range table.Columns {
		headers[i] = strings.ToUpper(column)
	}

	rows := make([][]string, 0, len(items))

	for _, item := range items {
		object, _ := item.(map[string]any)
		row := make([]string, len(table.Columns))

		for i, column := range table.Columns {
			row[i] = devnetCell(object[column])
		}

		rows = append(rows, row)
	}

	printTable(headers, rows)

	return true
}

func devnetCell(value any) string {
	switch v := value.(type) {
	case nil:
		return "-"
	case string:
		if v == "" {
			return "-"
		}

		return strings.Join(strings.Fields(v), " ")
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	default:
		encoded, _ := json.Marshal(v)

		return string(encoded)
	}
}

func completeDevnetNetworks(service string) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		response, err := runServerOperation(cmd, "devnet.list_networks", nil)
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		data, _ := response.Data.(map[string]any)
		items, _ := data["networks"].([]any)

		var names []string

		for _, item := range items {
			network, _ := item.(map[string]any)
			extra, _ := network["extra"].(map[string]any)
			services, _ := extra["services"].(map[string]any)

			if name, _ := network["name"].(string); name != "" && services[service] != nil {
				names = append(names, name)
			}
		}

		return names, cobra.ShellCompDirectiveNoFileComp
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

func devnetPathValue(p serviceapi.Param, arg string) (any, error) {
	var (
		value any
		err   error
	)

	switch p.Type {
	case "integer":
		value, err = strconv.ParseInt(arg, 10, 64)
	case "number":
		value, err = strconv.ParseFloat(arg, 64)
	case "boolean":
		value, err = strconv.ParseBool(arg)
	default:
		return arg, nil
	}

	if err != nil {
		return nil, fmt.Errorf("<%s> must be %s, got %q", p.Flag(), map[string]string{"integer": "an integer", "number": "a number", "boolean": "true or false"}[p.Type], arg)
	}

	return value, nil
}
