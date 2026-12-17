package server

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func requireRecordedFieldsKnown(t *testing.T, recording []byte, r reflect.Type) {
	t.Helper()

	var value any
	if err := json.Unmarshal(recording, &value); err != nil {
		t.Fatalf("recording is not JSON: %v", err)
	}

	for _, missing := range unknownFields(value, r, "") {
		t.Errorf("the recorded answer has %s, which %s drops", missing, r)
	}
}

func unknownFields(value any, t reflect.Type, at string) []string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	var missing []string

	switch v := value.(type) {
	case []any:
		if t.Kind() != reflect.Slice {
			return nil
		}

		for _, item := range v {
			missing = append(missing, unknownFields(item, t.Elem(), at+"[]")...)
		}
	case map[string]any:
		switch t.Kind() {
		case reflect.Map:
			for _, item := range v {
				missing = append(missing, unknownFields(item, t.Elem(), at+"{}")...)
			}
		case reflect.Struct:
			fields := jsonFields(t)

			for key, item := range v {
				field, ok := fields[key]
				if !ok {
					missing = append(missing, at+"."+key)

					continue
				}

				missing = append(missing, unknownFields(item, field.Type, at+"."+key)...)
			}
		}
	}

	return slices.Compact(slices.Sorted(slices.Values(missing)))
}

func jsonFields(t reflect.Type) map[string]reflect.StructField {
	fields := map[string]reflect.StructField{}

	for i := range t.NumField() {
		field := t.Field(i)
		if name, _, _ := strings.Cut(field.Tag.Get("json"), ","); name != "" && name != "-" {
			fields[name] = field
		}
	}

	return fields
}

func schemaMismatches(schema *openapi3.SchemaRef, t reflect.Type, at string, exact bool, opaque ...reflect.Type) []string {
	return schemaComparison{exact: exact, opaque: opaque, seen: map[schemaPair]bool{}}.mismatches(schema, t, at)
}

type schemaPair struct {
	schema *openapi3.Schema
	t      reflect.Type
}

type schemaComparison struct {
	exact  bool
	opaque []reflect.Type
	seen   map[schemaPair]bool
}

func (c schemaComparison) mismatches(schema *openapi3.SchemaRef, t reflect.Type, at string) []string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if schema == nil || schema.Value == nil || slices.Contains(c.opaque, t) || c.seen[schemaPair{schema.Value, t}] {
		return nil
	}

	c.seen[schemaPair{schema.Value, t}] = true

	s := schema.Value

	switch {
	case s.Type.Is("array"):
		if t.Kind() != reflect.Slice {
			return []string{at + " is an array in the spec, " + t.String() + " in R"}
		}

		return c.mismatches(s.Items, t.Elem(), at+"[]")
	case s.AdditionalProperties.Schema != nil && len(s.Properties) == 0:
		if t.Kind() != reflect.Map {
			return []string{at + " is a map in the spec, " + t.String() + " in R"}
		}

		return c.mismatches(s.AdditionalProperties.Schema, t.Elem(), at+"{}")
	}

	properties, required := map[string]*openapi3.SchemaRef{}, map[string]bool{}

	for _, part := range append([]*openapi3.SchemaRef{schema}, s.AllOf...) {
		for name, property := range part.Value.Properties {
			properties[name] = property
		}

		for _, name := range part.Value.Required {
			required[name] = true
		}
	}

	if len(properties) == 0 {
		return nil
	}

	if t.Kind() != reflect.Struct {
		return []string{at + " is an object in the spec, " + t.String() + " in R"}
	}

	var mismatches []string

	fields := jsonFields(t)

	for _, name := range slices.Sorted(maps.Keys(properties)) {
		field, ok := fields[name]
		if !ok {
			mismatches = append(mismatches, at+"."+name+" is in the spec but not in R")

			continue
		}

		if c.exact && required[name] != (field.Tag.Get("required") == "true") {
			mismatches = append(mismatches, at+"."+name+" is required in only one of the spec and R")
		}

		mismatches = append(mismatches, c.mismatches(properties[name], field.Type, at+"."+name)...)
	}

	if c.exact {
		for _, name := range slices.Sorted(maps.Keys(fields)) {
			if _, ok := properties[name]; !ok {
				mismatches = append(mismatches, at+"."+name+" is in R but not in the spec")
			}
		}
	}

	return mismatches
}
