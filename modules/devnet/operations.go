package devnet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"reflect"
	"strings"

	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
	"github.com/ethpandaops/panda/pkg/operations"
)

// Relay sends a request to a service on a devnet and returns its answer, or an
// operations.Error when the relay or the service refuses it.
type Relay func(ctx context.Context, network, service string, req serviceapi.Request) (operations.Media, error)

// GeneratedOperation is a service operation generated from specs/, with its
// definition, its arguments as agents see them and the executor that runs it.
type GeneratedOperation struct {
	operations.Definition

	Args    []operations.Arg
	Service serviceapi.Service
	Spec    serviceapi.Operation

	bind func(serviceapi.Service, serviceapi.Operation, Relay) operations.Binding
}

// Bind returns the operation's binding, which sends its requests through relay.
func (op GeneratedOperation) Bind(relay Relay) operations.Binding {
	return op.bind(op.Service, op.Spec, relay)
}

type typedOperation struct {
	definition operations.Definition
	args       []operations.Arg
	bind       func(serviceapi.Service, serviceapi.Operation, Relay) operations.Binding
}

func typed[A, R any](op *operations.Operation[A, R]) typedOperation {
	return typedOperation{definition: op.Definition, args: op.Args(), bind: func(svc serviceapi.Service, spec serviceapi.Operation, relay Relay) operations.Binding {
		return operations.Bind(op, func(ctx context.Context, args A) (R, error) {
			return execute[A, R](ctx, relay, svc, spec, op.Effect, args)
		})
	}}
}

var generated = generateOperations()

func generateOperations() []GeneratedOperation {
	var ops []GeneratedOperation

	for _, svc := range Services {
		for _, spec := range svc.Operations {
			op := GeneratedOperation{Service: svc, Spec: spec}

			if t, ok := typedOperations[spec.ID]; ok {
				op.Definition, op.Args, op.bind = t.definition, t.args, t.bind
			} else {
				op.Definition, op.Args, op.bind = inferredDefinition(svc, spec), inferredArgs(svc, spec), bindRelayed
			}

			ops = append(ops, op)
		}
	}

	return ops
}

func inferredDefinition(svc serviceapi.Service, spec serviceapi.Operation) operations.Definition {
	effect := operations.Read
	if spec.Trigger() {
		effect = operations.Trigger
	}

	return operations.Definition{
		ID:      spec.ID,
		Summary: serviceapi.Summary(svc, spec),
		Effect:  effect,
		Needs:   operations.NeedsFeature(svc.Name),
		Agent:   true,
	}
}

func inferredArgs(svc serviceapi.Service, spec serviceapi.Operation) []operations.Arg {
	args := []operations.Arg{{Name: serviceapi.NetworkArg, Type: "string", Required: true, Description: serviceapi.NetworkDescription(svc.Name)}}

	for _, p := range spec.Params {
		args = append(args, operations.Arg{Name: p.Name, Type: p.Type, Required: p.Required, Description: p.Description, Enum: p.Enum})
	}

	return args
}

func bindRelayed(svc serviceapi.Service, spec serviceapi.Operation, relay Relay) operations.Binding {
	op := &operations.Operation[operations.Body, operations.Media]{Definition: inferredDefinition(svc, spec)}

	return operations.Bind(op, func(ctx context.Context, body operations.Body) (operations.Media, error) {
		var request operations.Request

		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.UseNumber()

		if err := decoder.Decode(&request); err != nil {
			return operations.Media{}, operations.NewError(http.StatusBadRequest, "invalid request body: "+err.Error())
		}

		return send(ctx, relay, svc, spec, request.Args)
	})
}

func send(ctx context.Context, relay Relay, svc serviceapi.Service, spec serviceapi.Operation, args map[string]any) (operations.Media, error) {
	network, _ := args[serviceapi.NetworkArg].(string)
	if network == "" {
		return operations.Media{}, operations.NewError(http.StatusBadRequest, serviceapi.NetworkArg+" is required")
	}

	req, err := spec.Request(args)
	if err != nil {
		return operations.Media{}, operations.NewError(http.StatusBadRequest, err.Error())
	}

	return relay(ctx, network, svc.Name, req)
}

func execute[A, R any](ctx context.Context, relay Relay, svc serviceapi.Service, spec serviceapi.Operation, effect operations.Effect, args A) (R, error) {
	var result R

	encoded, err := json.Marshal(args)
	if err != nil {
		return result, fmt.Errorf("encoding %s arguments: %w", spec.ID, err)
	}

	var values map[string]any

	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()

	if err := decoder.Decode(&values); err != nil {
		return result, fmt.Errorf("encoding %s arguments: %w", spec.ID, err)
	}

	media, err := send(ctx, relay, svc, spec, values)
	if err != nil {
		return result, err
	}

	unreadable := func(reason string) error {
		if effect == operations.Trigger {
			reason = fmt.Sprintf("%s ran: %s accepted the request, but %s", spec.ID, svc.Name, reason)
		}

		return operations.NewError(http.StatusBadGateway, reason)
	}

	data, err := io.ReadAll(media.Body)
	if err != nil {
		return result, unreadable(fmt.Sprintf("reading the %s answer failed: %v", svc.Name, err))
	}

	if mediaType, _, _ := mime.ParseMediaType(media.ContentType); mediaType != "application/json" {
		return result, unreadable(fmt.Sprintf("%s answered %s with %q, not JSON", svc.Name, spec.ID, media.ContentType))
	}

	if err := fits(data, reflect.TypeFor[R](), "the answer"); err != nil {
		return result, unreadable(fmt.Sprintf("%s answered %s with JSON panda cannot read: %v", svc.Name, spec.ID, err))
	}

	if err := json.Unmarshal(data, &result); err != nil {
		return result, unreadable(fmt.Sprintf("%s answered %s with JSON panda cannot read: %v", svc.Name, spec.ID, err))
	}

	return result, nil
}

func fits(data json.RawMessage, t reflect.Type, where string) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return fmt.Errorf("%s is null", where)
	}

	switch t.Kind() {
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

// Operations returns every generated service operation in spec order.
func Operations() []GeneratedOperation {
	return generated
}

// Definitions returns the definitions of every generated service operation.
func Definitions() []operations.Definition {
	defs := make([]operations.Definition, 0, len(generated))
	for _, op := range generated {
		defs = append(defs, op.Definition)
	}

	return defs
}
