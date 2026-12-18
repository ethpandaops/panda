package catalog

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

const patternLimit = 1 << 10

func compilePattern(pattern string) (*regexp.Regexp, error) {
	if pattern == "" {
		return nil, nil
	}

	if len(pattern) > patternLimit {
		return nil, fmt.Errorf("pattern is longer than %d bytes", patternLimit)
	}

	return regexp.Compile(pattern)
}

// ValidateArgs checks values against an operation's arguments the way the
// server does, so a call the server would refuse never leaves the CLI. Values
// hold strings, json.Number, booleans, lists and objects.
func ValidateArgs(schema []Arg, values map[string]any) error {
	names := make([]string, 0, len(schema))
	for _, arg := range schema {
		names = append(names, arg.Name)
	}

	sent := make([]string, 0, len(values))
	for name := range values {
		sent = append(sent, name)
	}

	sort.Strings(sent)

	for _, name := range sent {
		if !slices.Contains(names, name) {
			return fmt.Errorf("unknown argument %q; the arguments are %s", name, orNone(names))
		}
	}

	for _, arg := range schema {
		value, present := values[arg.Name]
		if !present || value == nil {
			if arg.Required {
				return fmt.Errorf("%s is required", arg.Name)
			}

			continue
		}

		if err := checkType(arg.Name, arg.Type, value); err != nil {
			return err
		}

		if arg.Type == "array" && arg.Items != "" {
			items, _ := value.([]any)
			for i, item := range items {
				if err := checkType(fmt.Sprintf("%s[%d]", arg.Name, i), arg.Items, item); err != nil {
					return err
				}
			}
		}

		s, isString := value.(string)
		if !isString {
			continue
		}

		re, err := compilePattern(arg.Pattern)
		if err != nil {
			return fmt.Errorf("%s: %w", arg.Name, err)
		}

		switch {
		case s == "" && arg.Required:
			return fmt.Errorf("%s is required", arg.Name)
		case arg.Enum != nil && !slices.Contains(arg.Enum, s):
			return fmt.Errorf("%s must be one of %s, got %q", arg.Name, strings.Join(arg.Enum, ", "), s)
		case re != nil && !re.MatchString(s):
			return fmt.Errorf("%s must match %s, got %q", arg.Name, arg.Pattern, s)
		}
	}

	return nil
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}

	return strings.Join(names, ", ")
}

func checkType(name, typ string, value any) error {
	ok := true

	switch typ {
	case "string":
		_, ok = value.(string)
	case "boolean":
		_, ok = value.(bool)
	case "integer":
		n, isNumber := value.(json.Number)
		ok = isNumber && !strings.ContainsAny(n.String(), ".eE")
	case "number":
		_, ok = value.(json.Number)
	case "array":
		_, ok = value.([]any)
	case "object":
		_, ok = value.(map[string]any)
	}

	if !ok {
		return fmt.Errorf("%s must be %s", name, article(typ))
	}

	return nil
}

func article(typ string) string {
	switch typ {
	case "integer", "array", "object":
		return "an " + typ
	default:
		return "a " + typ
	}
}
