package cli

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

const networkArg = "network"

// argValue reads an operation argument from the command line, as a flag or by
// position. Numbers keep the digits that were typed.
type argValue struct {
	arg   operations.Arg
	value any
}

func (v *argValue) String() string { return "" }

func (v *argValue) Type() string {
	switch v.arg.Type {
	case "boolean":
		return "bool"
	case "array":
		return v.arg.Items
	case "object":
		return "name=value"
	case "any":
		return "json"
	default:
		return v.arg.Type
	}
}

func (v *argValue) usage() string {
	usage := inCommands(v.arg.Description)
	if len(v.arg.Enum) > 0 {
		usage += " (one of " + strings.Join(v.arg.Enum, ", ") + ")"
	}

	switch v.arg.Type {
	case "array":
		usage += " (repeatable, or a JSON array)"
	case "object":
		usage += " (repeatable, or a JSON object)"
	}

	return strings.TrimSpace(usage)
}

var operationID = regexp.MustCompile(`\b[a-z_]+\.[a-z_]+\b`)

// inCommands names the command for each operation text refers to by id.
func inCommands(text string) string {
	return operationID.ReplaceAllStringFunc(text, func(id string) string {
		if _, ok := knownOperation(id); !ok {
			return id
		}

		return "panda " + strings.ReplaceAll(kebab(id), ".", " ")
	})
}

func (v *argValue) Set(raw string) error {
	switch v.arg.Type {
	case "array":
		items, _ := v.value.([]any)

		if parsed, err := parseJSON(raw); err == nil {
			if list, ok := parsed.([]any); ok {
				items = append(items, list...)
				v.value = items

				return nil
			}
		}

		item, err := parseArg(v.arg.Items, raw)
		if err != nil {
			return err
		}

		items = append(items, item)
		v.value = items
	case "object":
		members, _ := v.value.(map[string]any)
		if members == nil {
			members = map[string]any{}
		}

		if parsed, err := parseJSON(raw); err == nil {
			object, ok := parsed.(map[string]any)
			if !ok {
				return fmt.Errorf("must be name=value or a JSON object, got %s", raw)
			}

			for name, value := range object {
				members[name] = value
			}
		} else {
			name, value, ok := strings.Cut(raw, "=")
			if !ok || name == "" {
				return fmt.Errorf("must be name=value or a JSON object, got %q", raw)
			}

			members[name] = value
		}

		v.value = members
	default:
		value, err := parseArg(v.arg.Type, raw)
		if err != nil {
			return err
		}

		v.value = value
	}

	return nil
}

func parseArg(typ, raw string) (any, error) {
	switch typ {
	case "integer":
		number, _ := parseJSON(raw)

		n, ok := number.(json.Number)
		if !ok {
			return nil, fmt.Errorf("must be an integer, got %q", raw)
		}

		if strings.ContainsAny(raw, ".eE") {
			return operations.ParseInteger(n)
		}

		return n, nil
	case "number":
		number, _ := parseJSON(raw)
		if n, ok := number.(json.Number); ok {
			return n, nil
		}

		return nil, fmt.Errorf("must be a number, got %q", raw)
	case "boolean":
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("must be true or false, got %q", raw)
		}

		return value, nil
	case "any", "object":
		if value, err := parseJSON(raw); err == nil {
			return value, nil
		}
	}

	return raw, nil
}

func parseJSON(raw string) (any, error) {
	if !json.Valid([]byte(raw)) {
		return nil, fmt.Errorf("not JSON: %s", raw)
	}

	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()

	var value any

	return value, decoder.Decode(&value)
}

func completeArg(def operations.Definition, arg operations.Arg) cobra.CompletionFunc {
	if len(arg.Enum) > 0 {
		return cobra.FixedCompletions(arg.Enum, cobra.ShellCompDirectiveNoFileComp)
	}

	return func(cmd *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		id, args := "", map[string]any{}

		switch arg.Name {
		case "datasource":
			id, args["type"] = operations.DatasourcesList.ID, def.Needs.Name
		case networkArg:
			id = operations.NetworkList.ID

			group, _, _ := strings.Cut(def.ID, ".")
			if _, ok := knownOperation(group + ".list_networks"); ok {
				id = group + ".list_networks"
			}
		default:
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		return listNames(cmd, id, args), cobra.ShellCompDirectiveNoFileComp
	}
}

func listNames(cmd *cobra.Command, id string, args map[string]any) []string {
	data, _, err := sendOperation(commandContext(cmd), id, args)
	if err != nil {
		return nil
	}

	rows, _ := tableRows(data, 1)
	names := make([]string, 0, len(rows))

	for _, row := range rows {
		var item struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}

		if json.Unmarshal(row, &item) != nil {
			continue
		}

		if item.ID == "" {
			item.ID = item.Name
		}

		names = append(names, item.ID)
	}

	return names
}
