package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
)

type typedConfig struct {
	Effect string `yaml:"effect"`
	Grant  string `yaml:"grant"`
	Name   string `yaml:"name"`
}

var effects = map[string]string{"read": "operations.Read", "trigger": "operations.Trigger"}

type typedOperation struct {
	spec   serviceapi.Operation
	effect string
	grant  string
	value  string
	args   string
	result string
}

type goTypes struct {
	prefix  string
	decls   map[string]string
	order   []string
	taken   map[string]string
	current string
	err     error
}

func newGoTypes(service string) *goTypes {
	return &goTypes{prefix: goName(service), decls: map[string]string{}, taken: map[string]string{}}
}

func (g *goTypes) claim(name, origin string) {
	if previous, ok := g.taken[name]; ok && previous != origin && g.err == nil {
		g.err = fmt.Errorf("%s and %s both become the Go name %s; give the operation another name under typed in services.yaml", previous, origin, name)
	}

	g.taken[name] = origin
}

func buildTyped(svc *service, cfg typedConfig, spec serviceapi.Operation, op *openapi3.Operation) (typedOperation, error) {
	effect, ok := effects[cfg.Effect]
	if !ok {
		return typedOperation{}, fmt.Errorf("services.yaml must set its effect to read or trigger, not %q", cfg.Effect)
	}

	if spec.Trigger() && cfg.Effect == "read" {
		return typedOperation{}, fmt.Errorf("services.yaml declares it a read, but %s changes something; declare it a trigger", spec.Method)
	}

	if cfg.Grant != svc.Name {
		return typedOperation{}, fmt.Errorf("services.yaml must set its grant to %s, the feature the relay checks, not %q", svc.Name, cfg.Grant)
	}

	media := successContent(op, "application/json")
	if media == nil {
		return typedOperation{}, fmt.Errorf("a typed operation needs a JSON success response, which the spec does not declare")
	}

	value := cfg.Name
	if value == "" {
		value = goName(svc.Name) + goName(spec.Command)
	}

	g := svc.types
	g.current = spec.ID
	g.claim(value, "operation "+spec.ID)
	g.claim(value+"Args", "the arguments of "+spec.ID)

	typed := typedOperation{spec: spec, effect: effect, grant: cfg.Grant, value: value, args: value + "Args"}
	typed.result = g.typeOf(media.Schema, value+"Result")
	g.declare(typed.args, argsStruct(svc.Name, spec.Params))

	if g.err != nil {
		return typedOperation{}, g.err
	}

	return typed, nil
}

func argsStruct(service string, params []serviceapi.Param) string {
	var b strings.Builder

	b.WriteString("struct {\n")
	fmt.Fprintf(&b, "%s string `json:%q required:\"true\" description:%q`\n",
		goName(serviceapi.NetworkArg), serviceapi.NetworkArg, serviceapi.NetworkDescription(service))

	for _, p := range params {
		typ, tag := paramType(p), p.Name
		if !p.Required {
			tag += ",omitempty"
		}

		fmt.Fprintf(&b, "%s %s `json:%q", goName(p.Name), typ, tag)

		if p.Required {
			b.WriteString(` required:"true"`)
		}

		if p.Description != "" {
			fmt.Fprintf(&b, " description:%q", p.Description)
		}

		if len(p.Enum) > 0 {
			fmt.Fprintf(&b, " enum:%q", strings.Join(p.Enum, ","))
		}

		b.WriteString("`\n")
	}

	b.WriteString("}")

	return b.String()
}

func paramType(p serviceapi.Param) string {
	typ := scalarType(p.Type)

	switch p.Type {
	case openapi3.TypeArray:
		return "[]" + scalarType(p.Items)
	case openapi3.TypeObject:
		return "map[string]any"
	case "any":
		return "any"
	}

	if !p.Required {
		return "*" + typ
	}

	return typ
}

func scalarType(typ string) string {
	switch typ {
	case openapi3.TypeString:
		return "string"
	case openapi3.TypeInteger:
		return "int64"
	case openapi3.TypeNumber:
		return "float64"
	case openapi3.TypeBoolean:
		return "bool"
	default:
		return "any"
	}
}

func (g *goTypes) typeOf(ref *openapi3.SchemaRef, name string) string {
	schema := resolve(ref)
	if schema == nil {
		return "any"
	}

	origin := "a type in the response of " + g.current
	if ref.Ref != "" {
		name = g.prefix + goName(ref.Ref[strings.LastIndexAny(ref.Ref, "/.")+1:])
		origin = "schema " + ref.Ref
	}

	switch typ := schemaType(schema); typ {
	case openapi3.TypeArray:
		return "[]" + g.typeOf(schema.Items, name+"Item")
	case openapi3.TypeObject:
		if len(schema.Properties) == 0 {
			if extra := schema.AdditionalProperties.Schema; extra != nil {
				return "map[string]" + g.typeOf(extra, name+"Value")
			}

			return "map[string]any"
		}

		g.claim(name, origin)

		if _, seen := g.decls[name]; !seen {
			g.decls[name] = ""
			g.declare(name, g.structOf(schema, name))
		}

		return name
	default:
		return scalarType(typ)
	}
}

func (g *goTypes) structOf(schema *openapi3.Schema, name string) string {
	var b strings.Builder

	b.WriteString("struct {\n")

	for _, wire := range slices.Sorted(maps.Keys(schema.Properties)) {
		typ := g.typeOf(schema.Properties[wire], name+goName(wire))
		_, object := g.decls[typ]
		required := slices.Contains(schema.Required, wire)

		var tag string

		switch {
		case required && !object:
			tag = fmt.Sprintf("`json:%q required:\"true\"`", wire)
		case required:
			typ, tag = "*"+typ, fmt.Sprintf("`json:%q required:\"true\"`", wire)
		case strings.HasPrefix(typ, "[]"), strings.HasPrefix(typ, "map["), typ == "any":
			tag = fmt.Sprintf("`json:%q`", wire+",omitempty")
		default:
			typ, tag = "*"+typ, fmt.Sprintf("`json:%q`", wire+",omitempty")
		}

		fmt.Fprintf(&b, "%s %s %s\n", goName(wire), typ, tag)
	}

	b.WriteString("}")

	return b.String()
}

func (g *goTypes) declare(name, decl string) {
	g.decls[name] = decl
	g.order = append(g.order, name)
}

var initialisms = map[string]string{"id": "ID", "ids": "IDs", "url": "URL", "api": "API", "ip": "IP", "http": "HTTP", "json": "JSON", "ssh": "SSH"}

func goName(s string) string {
	var b strings.Builder

	for _, word := range words(s) {
		if upper, ok := initialisms[word]; ok {
			b.WriteString(upper)

			continue
		}

		b.WriteString(strings.ToUpper(word[:1]) + word[1:])
	}

	return b.String()
}
