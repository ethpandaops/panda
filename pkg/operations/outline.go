package operations

import (
	"encoding/json"
	"reflect"
	"strings"
	"time"
)

func outlineType(t reflect.Type) string {
	switch {
	case t == reflect.TypeFor[time.Time]():
		return "RFC 3339 time"
	case t == reflect.TypeFor[json.RawMessage]():
		return "any"
	}

	switch t.Kind() {
	case reflect.Pointer:
		return outlineType(t.Elem())
	case reflect.Slice, reflect.Array:
		return "[" + outlineType(t.Elem()) + "]"
	case reflect.Map:
		return "{[key]: " + outlineType(t.Elem()) + "}"
	case reflect.Struct:
		fields := make([]string, 0, t.NumField())

		for i := range t.NumField() {
			name, options, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
			if name == "-" || name == "" {
				continue
			}

			if strings.HasPrefix(options, "omit") {
				name += "?"
			}

			fields = append(fields, name+": "+outlineType(t.Field(i).Type))
		}

		return "{" + strings.Join(fields, ", ") + "}"
	default:
		return argType(t)
	}
}
