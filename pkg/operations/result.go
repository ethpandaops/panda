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

// DecodeResult decodes JSON an upstream or the server answered into R. Unlike
// json.Unmarshal it refuses, at any depth, null, an object without a field R
// tags required:"true", and an object that shares no field with R, so an
// answer of another shape is an error instead of a value of zeros. Fields R
// does not name are dropped, and numbers in fields of type any keep every
// digit.
func DecodeResult[R any](data []byte) (R, error) {
	var result R

	if err := fits(data, reflect.TypeFor[R](), "the answer"); err != nil {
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

func fits(data json.RawMessage, t reflect.Type, where string) error {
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
			if err := fits(item, t.Elem(), fmt.Sprintf("%s[%q]", where, key)); err != nil {
				return err
			}
		}
	case reflect.Slice:
		var items []json.RawMessage
		if json.Unmarshal(data, &items) != nil {
			return nil
		}

		for i, item := range items {
			if err := fits(item, t.Elem(), fmt.Sprintf("%s[%d]", where, i)); err != nil {
				return err
			}
		}
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if json.Unmarshal(data, &fields) != nil {
			return nil
		}

		known := 0

		for i := range t.NumField() {
			field := t.Field(i)
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")

			value, present := fields[name]
			if present {
				known++
			}

			switch {
			case field.Tag.Get("required") == "true" && !present:
				return fmt.Errorf("%s has no %s", where, name)
			case present && !bytes.Equal(bytes.TrimSpace(value), []byte("null")):
				if err := fits(value, field.Type, where+"."+name); err != nil {
					return err
				}
			}
		}

		if known == 0 && len(fields) > 0 {
			return fmt.Errorf("%s has none of the fields the spec describes", where)
		}
	}

	return nil
}
