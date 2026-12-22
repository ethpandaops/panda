package operations

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Arg describes one argument of an operation. Agents read it from search, the
// CLI generates a positional argument or a flag from it, and Bind checks every
// request against it.
//
// Arguments come from the json, required, description, enum, pattern and flag
// tags of the argument struct's fields. The CLI takes a required argument by
// position, unless flag names a flag for it.
type Arg struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Items       string   `json:"items,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Description string   `json:"description,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`

	// Positional makes the CLI take the argument by position instead of as a flag.
	Positional bool `json:"-"`
	// Flag is the CLI flag's name.
	Flag string `json:"-"`

	pattern *regexp.Regexp
}

// argsOf panics on an invalid argument struct, which is a programming error
// that every start of the binary would hit.
func argsOf(t reflect.Type) []Arg {
	args := make([]Arg, 0, t.NumField())

	for i := range t.NumField() {
		field := t.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")

		arg := Arg{
			Name:        name,
			Type:        argType(field.Type),
			Required:    field.Tag.Get("required") == "true",
			Description: field.Tag.Get("description"),
			Pattern:     field.Tag.Get("pattern"),
			Flag:        field.Tag.Get("flag"),
		}
		_, named := field.Tag.Lookup("flag")
		arg.Positional = arg.Required && !named

		if arg.Type == "array" {
			arg.Items = argType(field.Type.Elem())
		}

		if arg.Flag == "" {
			arg.Flag = strings.ReplaceAll(name, "_", "-")
		}

		if enum := field.Tag.Get("enum"); enum != "" {
			arg.Enum = strings.Split(enum, ",")
		}

		if arg.Pattern != "" {
			arg.pattern = regexp.MustCompile(arg.Pattern)
		}

		if name == "" || (arg.Type != "string" && (arg.Pattern != "" || arg.Enum != nil)) {
			panic(fmt.Sprintf("%s.%s needs a json name, and pattern and enum apply only to strings", t.Name(), field.Name))
		}

		args = append(args, arg)
	}

	return args
}

func argType(t reflect.Type) string {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "integer"
	case reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Slice, reflect.Array:
		return "array"
	case reflect.Map, reflect.Struct:
		return "object"
	default:
		return "any"
	}
}

// decodeArgs decodes dst from the values it checked, not from data again: for a
// key data repeats, the two could read different values.
func decodeArgs(args []Arg, data json.RawMessage, dst any) error {
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(data, &sent); err != nil {
		return NewError(http.StatusBadRequest, "args must be an object")
	}

	for name := range sent {
		if !slices.ContainsFunc(args, func(arg Arg) bool { return arg.Name == name }) {
			return NewError(http.StatusBadRequest, fmt.Sprintf("unknown argument %q; the arguments are %s", name, argNames(args)))
		}
	}

	for _, arg := range args {
		value := sent[arg.Name]

		if err := arg.check(value); err != nil {
			return NewError(http.StatusBadRequest, err.Error())
		}

		if arg.Type == "integer" && bytes.ContainsAny(value, ".eE") && json.Unmarshal(value, new(float64)) == nil {
			n, err := ParseInteger(json.Number(value))
			if err != nil {
				return NewError(http.StatusBadRequest, arg.Name+" "+err.Error())
			}

			sent[arg.Name] = strconv.AppendInt(nil, n, 10)
		}
	}

	checked, err := json.Marshal(sent)
	if err != nil {
		return err
	}

	decoder := json.NewDecoder(bytes.NewReader(checked))
	decoder.UseNumber()

	if err := decoder.Decode(dst); err != nil {
		return NewError(http.StatusBadRequest, argumentError(args, err))
	}

	return nil
}

func (arg Arg) check(value json.RawMessage) error {
	if len(value) == 0 || string(value) == "null" {
		if arg.Required {
			return fmt.Errorf("%s is required", arg.Name)
		}

		return nil
	}

	if arg.Type != "string" {
		return nil
	}

	var s string

	switch err := json.Unmarshal(value, &s); {
	case err != nil:
		return fmt.Errorf("%s must be a string", arg.Name)
	case s == "" && arg.Required:
		return fmt.Errorf("%s is required", arg.Name)
	case arg.Enum != nil && !slices.Contains(arg.Enum, s):
		return fmt.Errorf("%s must be one of %s, got %q", arg.Name, strings.Join(arg.Enum, ", "), s)
	case arg.pattern != nil && !arg.pattern.MatchString(s):
		return fmt.Errorf("%s must match %s, got %q", arg.Name, arg.Pattern, s)
	}

	return nil
}

func argNames(args []Arg) string {
	if len(args) == 0 {
		return "none"
	}

	names := make([]string, len(args))
	for i, arg := range args {
		names[i] = arg.Name
	}

	return strings.Join(names, ", ")
}

func argumentError(args []Arg, err error) string {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		for _, arg := range args {
			if typeErr.Field == arg.Name {
				return fmt.Sprintf("%s must be %s, got %s", arg.Name, article(typeErr.Type), typeErr.Value)
			}
		}
	}

	return "invalid arguments: " + err.Error()
}

func article(t reflect.Type) string {
	switch kind := argType(t); {
	case strings.HasPrefix(t.Kind().String(), "uint"):
		return "a non-negative integer"
	case kind == "integer" || kind == "array" || kind == "object":
		return "an " + kind
	default:
		return "a " + kind
	}
}
