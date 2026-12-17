package serviceapi

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const NetworkArg = "network"

// NetworkDescription describes the network argument of service's operations.
func NetworkDescription(service string) string {
	return fmt.Sprintf("Devnet that runs %s; network.list with devnets_only lists devnets", service)
}

const (
	InPath  = "path"
	InQuery = "query"
	InBody  = "body"
	InJSON  = "json"
)

type Service struct {
	Name       string
	Title      string
	Operations []Operation
}

type Operation struct {
	Command      string
	ID           string
	Summary      string
	Description  string
	Method       string
	Path         string
	Params       []Param
	BodyRequired bool
	Table        *Table
}

type Param struct {
	Name        string
	Wire        string
	In          string
	Type        string
	Items       string
	Required    bool
	Description string
	Enum        []string
}

type Table struct {
	Rows    []string
	Columns []string
}

// Summary is the summary agents see for op, naming the service it runs on.
func Summary(svc Service, op Operation) string {
	return fmt.Sprintf("%s (%s, the devnet %s)", op.Summary, svc.Name, svc.Title)
}

func (op Operation) Trigger() bool {
	return op.Method != "GET"
}

var globalFlags = []string{"config", "help", "json", "log-level", "output"}

func (p Param) Flag() string {
	name := strings.ReplaceAll(p.Name, "_", "-")
	if slices.Contains(globalFlags, name) {
		return p.In + "-" + name
	}

	return name
}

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

type Request struct {
	Method string
	Path   string
	Query  url.Values
	Body   []byte
}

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
		return v.Int64()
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

func StreamingPath(path string) bool {
	return strings.HasSuffix(path, "/stream") || strings.HasSuffix(path, "/events") || strings.Contains(path, "/events/")
}
