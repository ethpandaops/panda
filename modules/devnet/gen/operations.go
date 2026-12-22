package main

import (
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
)

const maxColumns = 6

var (
	methods        = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	pathParam      = regexp.MustCompile(`\{([^}]+)\}`)
	columnPriority = []string{"id", "name", "title", "status"}
)

type service struct {
	serviceapi.Service
	spec    string
	skipped []string
}

func loadService(specPath string, cfg serviceConfig) (service, error) {
	doc, err := openapi3.NewLoader().LoadFromFile(specPath)
	if err != nil {
		return service{}, err
	}

	svc := service{Service: serviceapi.Service{Name: cfg.Name, Title: cfg.Title}, spec: cfg.Spec}
	seen := map[string]string{}
	used := map[string]bool{}

	for _, path := range slices.Sorted(maps.Keys(doc.Paths.Map())) {
		item := doc.Paths.Value(path)

		for _, method := range methods {
			op := item.GetOperation(method)
			if op == nil {
				continue
			}

			key := operationKey(method, path, op)

			if reason, ok := cfg.Exclude[key]; ok {
				used[key] = true
				svc.skipped = append(svc.skipped, fmt.Sprintf("%s: %s", key, reason))

				continue
			}

			if reason := unsupported(path, op); reason != "" {
				svc.skipped = append(svc.skipped, fmt.Sprintf("%s: %s", key, reason))

				continue
			}

			operation, err := buildOperation(cfg, key, method, path, item, op)
			if err != nil {
				return service{}, fmt.Errorf("%s (%s %s): %w; fix the spec or exclude the operation in services.yaml", key, method, path, err)
			}

			if other, dup := seen[operation.ID]; dup {
				return service{}, fmt.Errorf("%s and %s both become %s; name one under commands in services.yaml", other, key, operation.ID)
			}

			used[key] = true
			seen[operation.ID] = key
			svc.Operations = append(svc.Operations, operation)
		}
	}

	keys := slices.Concat(slices.Collect(maps.Keys(cfg.Exclude)), slices.Collect(maps.Keys(cfg.Commands)), slices.Collect(maps.Keys(cfg.Tables)))
	for _, key := range slices.Sorted(slices.Values(keys)) {
		if !used[key] {
			return service{}, fmt.Errorf("services.yaml names %s, which the spec does not have or skips", key)
		}
	}

	sort.Slice(svc.Operations, func(i, j int) bool { return svc.Operations[i].Command < svc.Operations[j].Command })

	return svc, nil
}

func unsupported(path string, op *openapi3.Operation) string {
	switch {
	case !strings.HasPrefix(path, "/api/"):
		return "outside /api/, which the relay does not carry"
	case serviceapi.StreamingPath(path), successContent(op, "text/event-stream") != nil:
		return "event stream, which the relay does not carry"
	case successContent(op, "application/octet-stream") != nil:
		return "binary download"
	case op.RequestBody != nil && jsonContent(op.RequestBody.Value.Content) == nil:
		return "request body is not JSON"
	}

	for _, ref := range op.Parameters {
		if p := ref.Value; p.Required && p.In != openapi3.ParameterInPath && p.In != openapi3.ParameterInQuery {
			return fmt.Sprintf("needs %s parameter %q", p.In, p.Name)
		}
	}

	return ""
}

func operationKey(method, path string, op *openapi3.Operation) string {
	if op.OperationID != "" {
		return op.OperationID
	}

	return method + " " + path
}

func buildOperation(cfg serviceConfig, key, method, path string, item *openapi3.PathItem, op *openapi3.Operation) (serviceapi.Operation, error) {
	command := cfg.Commands[key]
	if command == "" && op.OperationID == "" {
		return serviceapi.Operation{}, fmt.Errorf("no operationId; name it under commands in services.yaml")
	}

	if command == "" {
		command = kebab(op.OperationID)
	}

	operation := serviceapi.Operation{
		Command: command,
		ID:      cfg.Name + "." + strings.ReplaceAll(command, "-", "_"),
		Summary: strings.TrimSuffix(oneLine(op.Summary), "."),
		Method:  method,
		Path:    path,
	}

	if description := oneLine(op.Description); description != operation.Summary {
		operation.Description = description
	}

	if operation.Summary == "" {
		operation.Summary, operation.Description = firstSentence(operation.Description), ""
	}

	if operation.Summary == "" {
		return operation, fmt.Errorf("no summary or description")
	}

	params, err := parameters(path, item, op)
	if err != nil {
		return operation, err
	}

	if op.RequestBody != nil {
		body, err := bodyParams(op.RequestBody.Value)
		if err != nil {
			return operation, err
		}

		params = append(params, body...)
		operation.BodyRequired = op.RequestBody.Value.Required
	}

	names := map[string]bool{serviceapi.NetworkArg: true}
	for _, p := range params {
		if names[p.Name] {
			return operation, fmt.Errorf("two arguments named %q", p.Name)
		}

		names[p.Name] = true
	}

	operation.Params = params

	if operation.Table, err = responseTable(op, cfg.Tables[key]); err != nil {
		return operation, err
	}

	if media := successContent(op, "application/json"); media != nil {
		operation.Returns = outline(media.Schema, outlineDepth)
	}

	return operation, nil
}

func parameters(path string, item *openapi3.PathItem, op *openapi3.Operation) ([]serviceapi.Param, error) {
	var all openapi3.Parameters

	for _, ref := range item.Parameters {
		if op.Parameters.GetByInAndName(ref.Value.In, ref.Value.Name) == nil {
			all = append(all, ref)
		}
	}

	all = append(all, op.Parameters...)

	var params []serviceapi.Param

	for _, match := range pathParam.FindAllStringSubmatch(path, -1) {
		p := all.GetByInAndName(openapi3.ParameterInPath, match[1])
		if p == nil {
			return nil, fmt.Errorf("path parameter {%s} is not declared", match[1])
		}

		param := toParam(p.Name, serviceapi.InPath, p.Schema, p.Description)
		param.Required = true
		params = append(params, param)
	}

	for _, ref := range all {
		p := ref.Value

		switch p.In {
		case openapi3.ParameterInPath:
			if !strings.Contains(path, "{"+p.Name+"}") {
				return nil, fmt.Errorf("path parameter %q is not in the path", p.Name)
			}
		case openapi3.ParameterInQuery:
			param := toParam(p.Name, serviceapi.InQuery, p.Schema, p.Description)
			param.Required = p.Required
			params = append(params, param)
		}
	}

	return params, nil
}

func bodyParams(body *openapi3.RequestBody) ([]serviceapi.Param, error) {
	media := jsonContent(body.Content)
	schema := resolve(media.Schema)

	if schema == nil || len(schema.Properties) == 0 {
		param := toParam("body", serviceapi.InJSON, media.Schema, body.Description)
		param.Required = body.Required

		return []serviceapi.Param{param}, nil
	}

	var params []serviceapi.Param

	for _, wire := range slices.Sorted(maps.Keys(schema.Properties)) {
		prop := schema.Properties[wire]
		if prop.Value != nil && prop.Value.ReadOnly {
			continue
		}

		param := toParam(wire, serviceapi.InBody, prop, "")
		param.Required = body.Required && slices.Contains(schema.Required, wire)
		params = append(params, param)
	}

	sort.SliceStable(params, func(i, j int) bool { return params[i].Required && !params[j].Required })

	return params, nil
}

func toParam(wire, in string, ref *openapi3.SchemaRef, description string) serviceapi.Param {
	param := serviceapi.Param{Name: snake(wire), Wire: wire, In: in, Description: oneLine(description)}

	schema := resolve(ref)
	if schema == nil {
		param.Type = "any"

		return param
	}

	if param.Description == "" {
		param.Description = oneLine(schema.Description)
	}

	param.Type = schemaType(schema)
	if param.Type == "array" {
		param.Items = schemaType(resolve(schema.Items))
	}

	for _, value := range schema.Enum {
		if s, ok := value.(string); ok {
			param.Enum = append(param.Enum, s)
		}
	}

	return param
}

func resolve(ref *openapi3.SchemaRef) *openapi3.Schema {
	if ref == nil || ref.Value == nil {
		return nil
	}

	schema := ref.Value
	if len(schema.AllOf) == 0 {
		return schema
	}

	if len(schema.AllOf) == 1 && len(schema.Properties) == 0 {
		inner := *resolve(schema.AllOf[0])
		if schema.Description != "" {
			inner.Description = schema.Description
		}

		return &inner
	}

	merged := openapi3.NewObjectSchema()
	merged.Description = schema.Description

	for _, part := range append(slices.Clone(schema.AllOf), openapi3.NewSchemaRef("", &openapi3.Schema{Properties: schema.Properties, Required: schema.Required})) {
		if p := resolve(part); p != nil {
			maps.Copy(merged.Properties, p.Properties)
			merged.Required = append(merged.Required, p.Required...)
		}
	}

	return merged
}

func schemaType(schema *openapi3.Schema) string {
	if schema == nil {
		return "any"
	}

	for _, typ := range schema.Type.Slice() {
		if typ != openapi3.TypeNull {
			return typ
		}
	}

	switch {
	case len(schema.Properties) > 0 || schema.AdditionalProperties.Schema != nil:
		return openapi3.TypeObject
	case schema.Items != nil:
		return openapi3.TypeArray
	default:
		return "any"
	}
}

func responseTable(op *openapi3.Operation, cfg tableConfig) (*serviceapi.Table, error) {
	configured := len(cfg.Rows) > 0 || len(cfg.Columns) > 0

	media := successContent(op, "application/json")
	if media == nil {
		if configured {
			return nil, fmt.Errorf("services.yaml sets a table, but the response is not JSON")
		}

		return nil, nil
	}

	rows, item := findRows(resolve(media.Schema), 2)
	if len(cfg.Rows) > 0 {
		rows, item = namedRows(resolve(media.Schema), cfg.Rows)
	}

	if item == nil {
		if configured {
			return nil, fmt.Errorf("services.yaml sets a table, but the response has no list of objects at %v", cfg.Rows)
		}

		return nil, nil
	}

	columns := cfg.Columns
	scalars := scalarFields(item)

	for _, column := range columns {
		if !slices.Contains(scalars, column) {
			return nil, fmt.Errorf("services.yaml column %q is not a scalar field of the rows (%s)", column, strings.Join(scalars, ", "))
		}
	}

	if len(columns) == 0 {
		columns = defaultColumns(scalars)
	}

	if len(columns) == 0 {
		return nil, nil
	}

	return &serviceapi.Table{Rows: rows, Columns: columns}, nil
}

const outlineDepth = 5

func outline(ref *openapi3.SchemaRef, depth int) string {
	schema := resolve(ref)

	switch typ := schemaType(schema); {
	case typ == openapi3.TypeArray:
		return "[" + outline(schema.Items, depth) + "]"
	case typ != openapi3.TypeObject:
		return typ
	case depth == 0:
		return "{...}"
	case len(schema.Properties) == 0:
		if extra := schema.AdditionalProperties.Schema; extra != nil {
			return "{[key]: " + outline(extra, depth-1) + "}"
		}

		return "{...}"
	}

	fields := make([]string, 0, len(schema.Properties))

	for _, name := range slices.Sorted(maps.Keys(schema.Properties)) {
		field := name + ": " + outline(schema.Properties[name], depth-1)

		if value := resolve(schema.Properties[name]); value.Nullable || value.Type.Includes(openapi3.TypeNull) {
			field += " | null"
		}

		fields = append(fields, field)
	}

	return "{" + strings.Join(fields, ", ") + "}"
}

func namedRows(schema *openapi3.Schema, keys []string) ([]string, *openapi3.Schema) {
	for _, key := range keys {
		if schema == nil {
			return nil, nil
		}

		schema = resolve(schema.Properties[key])
	}

	if _, item := findRows(schema, 0); item != nil {
		return keys, item
	}

	return nil, nil
}

func findRows(schema *openapi3.Schema, depth int) ([]string, *openapi3.Schema) {
	if schema == nil {
		return nil, nil
	}

	if schemaType(schema) == openapi3.TypeArray {
		if item := resolve(schema.Items); schemaType(item) == openapi3.TypeObject && len(item.Properties) > 0 {
			return []string{}, item
		}

		return nil, nil
	}

	if depth == 0 {
		return nil, nil
	}

	if data, ok := schema.Properties["data"]; ok {
		if rows, item := findRows(resolve(data), depth-1); item != nil {
			return append([]string{"data"}, rows...), item
		}
	}

	var found []string

	for _, name := range slices.Sorted(maps.Keys(schema.Properties)) {
		if prop := resolve(schema.Properties[name]); schemaType(prop) == openapi3.TypeArray {
			if _, item := findRows(prop, 0); item != nil {
				found = append(found, name)
			}
		}
	}

	if len(found) != 1 {
		return nil, nil
	}

	_, item := findRows(resolve(schema.Properties[found[0]]), 0)

	return found, item
}

func scalarFields(item *openapi3.Schema) []string {
	var fields []string

	for _, name := range slices.Sorted(maps.Keys(item.Properties)) {
		switch schemaType(resolve(item.Properties[name])) {
		case openapi3.TypeString, openapi3.TypeInteger, openapi3.TypeNumber, openapi3.TypeBoolean:
			fields = append(fields, name)
		}
	}

	return fields
}

func defaultColumns(scalars []string) []string {
	var columns []string

	for _, name := range columnPriority {
		if slices.Contains(scalars, name) {
			columns = append(columns, name)
		}
	}

	for _, name := range scalars {
		if len(columns) == maxColumns {
			break
		}

		if !slices.Contains(columns, name) {
			columns = append(columns, name)
		}
	}

	return columns
}

func successContent(op *openapi3.Operation, mediaType string) *openapi3.MediaType {
	if op.Responses == nil {
		return nil
	}

	for status := 200; status < 300; status++ {
		if ref := op.Responses.Status(status); ref != nil && ref.Value != nil {
			return ref.Value.Content[mediaType]
		}
	}

	return nil
}

func jsonContent(content openapi3.Content) *openapi3.MediaType {
	if media := content["application/json"]; media != nil {
		return media
	}

	if media, ok := content["*/*"]; ok && len(content) == 1 {
		return media
	}

	return nil
}
