package operations

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Arg describes one argument of a typed operation. Agents read it from
// search, the CLI builds its generic calls from it, and Bind validates every
// request against it.
//
// Arguments come from the json, required, description, enum, pattern and
// passthrough tags of the argument struct's fields. A passthrough tag names
// what an argument hands to the upstream unchanged, such as sql, which makes
// the upstream decide the shape of the result. An expression tag names the
// language of an argument that selects data but cannot change the shape of
// the answer, such as promql, whose every answer is one of Prometheus's four
// result types; a language counts only on an operation that reads the
// datasource fixedShapeLanguages names for it.
type Arg struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Required    bool     `json:"required,omitempty"`
	Description string   `json:"description,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
}

var freeFormNames = []string{"sql", "query", "path", "url", "uri", "endpoint", "method", "accept", "format"}

var fixedShapeLanguages = map[string]Requirement{"promql": NeedsDatasource("prometheus")}

type freeFormField struct {
	path, language string
}

func lastWord(name string) string {
	start := 0

	for i, r := range name {
		switch {
		case r == '_' || r == '-' || r == '.':
			start = i + 1
		case unicode.IsUpper(r) && i > 0 && unicode.IsLower(rune(name[i-1])):
			start = i
		}
	}

	return strings.ToLower(name[start:])
}

func freeFormFields(t reflect.Type, prefix string, seen map[reflect.Type]bool) []freeFormField {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		t = t.Elem()
	}

	if t.Kind() != reflect.Struct || seen[t] {
		return nil
	}

	seen[t] = true

	var found []freeFormField

	for i := range t.NumField() {
		field := t.Field(i)

		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if !field.IsExported() || name == "-" {
			continue
		}

		if name == "" {
			name = field.Name
		}

		path := prefix + name

		switch kind, language := field.Tag.Get("passthrough"), field.Tag.Get("expression"); {
		case kind != "":
			found = append(found, freeFormField{path: fmt.Sprintf("%s (%s)", path, kind)})
		case language != "":
			found = append(found, freeFormField{path: fmt.Sprintf("%s (%s)", path, language), language: language})
		case field.Tag.Get("enum") == "" && slices.Contains(freeFormNames, lastWord(name)):
			found = append(found, freeFormField{path: path})
		}

		found = append(found, freeFormFields(field.Type, path+".", seen)...)
	}

	return found
}

// Args returns the arguments of op, read from the tags of A. The registry
// refuses to start when A is not a struct or its tags are invalid.
func (op *Operation[A, R]) Args() []Arg {
	args, _, _ := argsOf(reflect.TypeFor[A]())

	return args
}

func argsOf(t reflect.Type) ([]Arg, map[string]*regexp.Regexp, error) {
	if t.Kind() != reflect.Struct {
		return nil, nil, fmt.Errorf("arguments must be a struct, not %s", t)
	}

	args := make([]Arg, 0, t.NumField())
	patterns := map[string]*regexp.Regexp{}

	for i := range t.NumField() {
		field := t.Field(i)

		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if !field.IsExported() || name == "-" {
			continue
		}

		if name == "" {
			return nil, nil, fmt.Errorf("%s.%s has no json name", t.Name(), field.Name)
		}

		arg := Arg{
			Name:        name,
			Type:        argType(field.Type),
			Required:    field.Tag.Get("required") == "true",
			Description: field.Tag.Get("description"),
			Pattern:     field.Tag.Get("pattern"),
		}

		if enum := field.Tag.Get("enum"); enum != "" {
			arg.Enum = strings.Split(enum, ",")
		}

		if (arg.Pattern != "" || arg.Enum != nil) && arg.Type != "string" {
			return nil, nil, fmt.Errorf("%s.%s: pattern and enum apply only to strings", t.Name(), field.Name)
		}

		if arg.Pattern != "" {
			re, err := regexp.Compile(arg.Pattern)
			if err != nil {
				return nil, nil, fmt.Errorf("%s.%s: %w", t.Name(), field.Name, err)
			}

			patterns[arg.Name] = re
		}

		args = append(args, arg)
	}

	return args, patterns, nil
}

func itemsOf(t reflect.Type) map[string]string {
	if t.Kind() != reflect.Struct {
		return nil
	}

	items := map[string]string{}

	for i := range t.NumField() {
		field := t.Field(i)

		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if !field.IsExported() || name == "" || name == "-" {
			continue
		}

		ft := field.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}

		if ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array {
			items[name] = argType(ft.Elem())
		}
	}

	return items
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

func validate(args []Arg, patterns map[string]*regexp.Regexp, sent map[string]json.RawMessage) error {
	for name := range sent {
		if !slices.ContainsFunc(args, func(arg Arg) bool { return arg.Name == name }) {
			return NewError(http.StatusBadRequest, fmt.Sprintf("unknown argument %q; the arguments are %s", name, argNames(args)))
		}
	}

	for _, arg := range args {
		value, present := sent[arg.Name]
		if !present || string(value) == "null" {
			if arg.Required {
				return NewError(http.StatusBadRequest, arg.Name+" is required")
			}

			continue
		}

		if arg.Type != "string" {
			continue
		}

		var s string
		if json.Unmarshal(value, &s) != nil {
			return NewError(http.StatusBadRequest, arg.Name+" must be a string")
		}

		switch {
		case s == "" && arg.Required:
			return NewError(http.StatusBadRequest, arg.Name+" is required")
		case arg.Enum != nil && !slices.Contains(arg.Enum, s):
			return NewError(http.StatusBadRequest, fmt.Sprintf("%s must be one of %s, got %q", arg.Name, strings.Join(arg.Enum, ", "), s))
		case patterns[arg.Name] != nil && !patterns[arg.Name].MatchString(s):
			return NewError(http.StatusBadRequest, fmt.Sprintf("%s must match %s, got %q", arg.Name, arg.Pattern, s))
		}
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

func argumentError(args []Arg, err error) error {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		for _, arg := range args {
			if typeErr.Field == arg.Name {
				return NewError(http.StatusBadRequest, fmt.Sprintf("%s must be %s, got %s", arg.Name, article(typeErr.Type), typeErr.Value))
			}
		}
	}

	return NewError(http.StatusBadRequest, "invalid arguments: "+err.Error())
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
