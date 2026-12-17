package operations

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
)

// DecodeResult decodes upstream or server JSON into R. It rejects null results,
// null list entries, missing or null required fields and objects with no known
// fields. A required field tagged nullable:"true" may be null. A required
// object may be empty if all its children are optional.
// Fields R does not name are dropped, and numbers in fields of type any keep
// every digit.
func DecodeResult[R any](data []byte) (R, error) {
	var result R

	if err := fits(data, reflect.TypeFor[R](), "the answer", false); err != nil {
		return result, err
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	if err := decoder.Decode(&result); err != nil {
		return result, err
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return result, errors.New("the answer has data after its JSON value")
	}

	return result, nil
}

func fits(data json.RawMessage, t reflect.Type, where string, requiredField bool) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if t == reflect.TypeFor[json.RawMessage]() {
		return nil
	}

	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return fmt.Errorf("%s is null", where)
	}

	switch t.Kind() {
	case reflect.Map:
		var items map[string]json.RawMessage
		if t.Elem().Kind() == reflect.Interface || json.Unmarshal(data, &items) != nil {
			return nil
		}

		for key, item := range items {
			if err := fits(item, t.Elem(), fmt.Sprintf("%s[%q]", where, key), false); err != nil {
				return err
			}
		}
	case reflect.Slice:
		var items []json.RawMessage
		if json.Unmarshal(data, &items) != nil {
			return nil
		}

		for i, item := range items {
			if err := fits(item, t.Elem(), fmt.Sprintf("%s[%d]", where, i), false); err != nil {
				return err
			}
		}
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if json.Unmarshal(data, &fields) != nil {
			return nil
		}

		known := false

		for i := range t.NumField() {
			field := t.Field(i)
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")

			value, present := fields[name]
			required := field.Tag.Get("required") == "true"
			if !present && required {
				return fmt.Errorf("%s has no %s", where, name)
			}

			known = known || present
			if !present || (string(value) == "null" && (!required || field.Tag.Get("nullable") == "true")) {
				continue
			}

			if err := fits(value, field.Type, where+"."+name, required); err != nil {
				return err
			}
		}

		allowEmpty := requiredField || t.NumField() == 0
		if !known && (!allowEmpty || len(fields) > 0) {
			return fmt.Errorf("%s has none of the fields the spec describes", where)
		}
	}

	return nil
}
