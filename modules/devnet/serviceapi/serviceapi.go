// Package serviceapi describes the API operations of devnet services that
// panda generates from their OpenAPI specs (see specs/README.md), and builds
// the relay request of an operation from its arguments.
package serviceapi

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

// NetworkArg is the argument every operation takes to name the devnet; it is
// not part of the service's own request.
const NetworkArg = "network"

// Where a parameter goes in the service request.
const (
	InPath  = "path"
	InQuery = "query"
	// InBody is a property of a JSON object body.
	InBody = "body"
	// InJSON is the whole JSON body.
	InJSON = "json"
)

// Service is a devnet service whose API panda exposes as commands and
// operations.
type Service struct {
	Name string
	// Title says what the service is on a devnet, e.g. "test runner".
	Title      string
	Operations []Operation
}

// Operation is one call of a service API.
type Operation struct {
	// Command is the CLI command name and ID the server operation id.
	Command string
	ID      string
	Summary string
	// Description is longer help; it may be empty.
	Description  string
	Method       string
	Path         string
	Params       []Param
	BodyRequired bool
	// Table, when set, says how to show the response as a table.
	Table *Table
}

// Param is an argument of an operation.
type Param struct {
	// Name is the argument name; Wire its name in the service request.
	Name string
	Wire string
	In   string
	// Type is string, integer, number, boolean, array or object; Items is the
	// type of an array's items.
	Type        string
	Items       string
	Required    bool
	Description string
	Enum        []string
}

// Table names the list in a response to show as rows, by the keys that lead
// to it from the response root, and the row fields to show as columns.
type Table struct {
	Rows    []string
	Columns []string
}

// Trigger reports whether the operation changes the service.
func (op Operation) Trigger() bool {
	return op.Method != "GET"
}

var globalFlags = []string{"config", "help", "json", "log-level", "output"}

// Flag returns the CLI flag of a query or body parameter. A parameter named
// like a flag every panda command has gets its location as a prefix, such as
// --body-config.
func (p Param) Flag() string {
	name := strings.ReplaceAll(p.Name, "_", "-")
	if slices.Contains(globalFlags, name) {
		return p.In + "-" + name
	}

	return name
}

// Usage returns the panda command line that runs the operation, with
// placeholders for the network, the path parameters and the required flags.
func (op Operation) Usage(service string) string {
	parts := []string{"panda", service, "<network>", op.Command}

	for _, p := range op.Params {
		placeholder := "<" + strings.ReplaceAll(p.Name, "_", "-") + ">"

		switch {
		case p.In == InPath:
			parts = append(parts, placeholder)
		case p.Required:
			parts = append(parts, "--"+p.Flag(), placeholder)
		}
	}

	return strings.Join(parts, " ")
}

// Request is a service request built from an operation's arguments.
type Request struct {
	Method string
	Path   string
	Query  url.Values
	// Body is the JSON body, or nil for none.
	Body []byte
}

// Request validates args, keyed by parameter name, and builds the service
// request. NetworkArg is ignored; any other unknown argument is an error.
func (op Operation) Request(args map[string]any) (Request, error) {
	req := Request{Method: op.Method, Path: op.Path, Query: url.Values{}}

	for name := range args {
		if name != NetworkArg && !slices.ContainsFunc(op.Params, func(p Param) bool { return p.Name == name }) {
			return req, fmt.Errorf("unknown argument %q; %s takes %s", name, op.ID, op.argNames())
		}
	}

	var body map[string]any

	for _, p := range op.Params {
		raw, ok := args[p.Name]
		if !ok || raw == nil {
			if p.Required {
				return req, fmt.Errorf("argument %q is required", p.Name)
			}

			continue
		}

		value, err := p.convert(raw)
		if err != nil {
			return req, err
		}

		switch p.In {
		case InPath:
			segment := fmt.Sprint(value)
			if segment == "" || segment == "." || segment == ".." || strings.Contains(segment, "/") {
				return req, fmt.Errorf("argument %q must be a single path segment, got %q", p.Name, segment)
			}

			req.Path = strings.Replace(req.Path, "{"+p.Wire+"}", url.PathEscape(segment), 1)
		case InQuery:
			for _, v := range queryValues(value) {
				req.Query.Add(p.Wire, v)
			}
		case InBody:
			if body == nil {
				body = map[string]any{}
			}

			body[p.Wire] = value
		case InJSON:
			encoded, err := json.Marshal(value)
			if err != nil {
				return req, fmt.Errorf("encoding %q: %w", p.Name, err)
			}

			req.Body = encoded
		}
	}

	if body == nil && req.Body == nil && op.BodyRequired {
		body = map[string]any{}
	}

	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return req, fmt.Errorf("encoding the request body: %w", err)
		}

		req.Body = encoded
	}

	return req, nil
}

func (op Operation) argNames() string {
	names := []string{NetworkArg}
	for _, p := range op.Params {
		names = append(names, p.Name)
	}

	return strings.Join(names, ", ")
}

func (p Param) convert(raw any) (any, error) {
	value, err := convertValue(p.Type, p.Items, raw)
	if err != nil {
		return nil, fmt.Errorf("argument %q: %w", p.Name, err)
	}

	if s, ok := value.(string); ok && len(p.Enum) > 0 && !slices.Contains(p.Enum, s) {
		allowed := make([]string, len(p.Enum))
		for i, v := range p.Enum {
			allowed[i] = strconv.Quote(v)
		}

		return nil, fmt.Errorf("argument %q must be one of %s, got %q", p.Name, strings.Join(allowed, ", "), s)
	}

	return value, nil
}

func convertValue(typ, items string, raw any) (any, error) {
	switch typ {
	case "integer":
		return toInteger(raw)
	case "number":
		return toNumber(raw)
	case "boolean":
		return toBoolean(raw)
	case "array":
		return toArray(items, raw)
	case "object":
		if m, ok := raw.(map[string]any); ok {
			return m, nil
		}

		return nil, fmt.Errorf("must be an object, got %T", raw)
	default:
		switch v := raw.(type) {
		case string:
			return v, nil
		case float64, int, int64, bool, json.Number:
			return fmt.Sprint(v), nil
		default:
			return nil, fmt.Errorf("must be a string, got %T", raw)
		}
	}
}

func toInteger(raw any) (int64, error) {
	switch v := raw.(type) {
	case int:
		return int64(v), nil
	case int64:
		return v, nil
	case float64:
		if v == float64(int64(v)) {
			return int64(v), nil
		}
	case json.Number:
		return operations.ParseInteger(v)
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return n, nil
		}
	}

	return 0, fmt.Errorf("must be an integer, got %v", raw)
}

func toNumber(raw any) (float64, error) {
	switch v := raw.(type) {
	case int:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case float64:
		return v, nil
	case json.Number:
		return v.Float64()
	case string:
		if n, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return n, nil
		}
	}

	return 0, fmt.Errorf("must be a number, got %v", raw)
}

func toBoolean(raw any) (bool, error) {
	switch v := raw.(type) {
	case bool:
		return v, nil
	case string:
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			return b, nil
		}
	}

	return false, fmt.Errorf("must be true or false, got %v", raw)
}

func toArray(items string, raw any) ([]any, error) {
	var in []any

	switch v := raw.(type) {
	case []any:
		in = v
	case []string:
		for _, s := range v {
			in = append(in, s)
		}
	default:
		return nil, fmt.Errorf("must be an array, got %T", raw)
	}

	out := make([]any, 0, len(in))

	for _, item := range in {
		converted, err := convertValue(items, "", item)
		if err != nil {
			return nil, fmt.Errorf("item %v: %w", item, err)
		}

		out = append(out, converted)
	}

	return out, nil
}

func queryValues(value any) []string {
	switch v := value.(type) {
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			out = append(out, queryValues(item)...)
		}

		return out
	case string:
		return []string{v}
	case int64:
		return []string{strconv.FormatInt(v, 10)}
	case float64:
		return []string{strconv.FormatFloat(v, 'f', -1, 64)}
	case bool:
		return []string{strconv.FormatBool(v)}
	default:
		encoded, _ := json.Marshal(v)

		return []string{string(encoded)}
	}
}

// StreamingPath reports whether an API path serves an event stream, which the
// devnet relay does not carry: it buffers responses, so a stream would hang
// until the request times out.
func StreamingPath(path string) bool {
	return strings.HasSuffix(path, "/stream") || strings.HasSuffix(path, "/events") || strings.Contains(path, "/events/")
}
