package devnet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"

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
	Items   map[string]string
	Media   bool
	Service serviceapi.Service
	Spec    serviceapi.Operation

	bind func(serviceapi.Service, serviceapi.Operation, Relay) operations.Binding
}

// Bind returns the operation's binding, which sends its requests through relay.
func (op GeneratedOperation) Bind(relay Relay) operations.Binding {
	return op.bind(op.Service, op.Spec, relay)
}

type typedOperation struct {
	declaration operations.Declaration
	bind        func(serviceapi.Service, serviceapi.Operation, Relay) operations.Binding
}

func typed[A, R any](op *operations.Operation[A, R]) typedOperation {
	return typedOperation{declaration: operations.Declare(op), bind: func(svc serviceapi.Service, spec serviceapi.Operation, relay Relay) operations.Binding {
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
			t := typedOperations[spec.ID]
			d := t.declaration
			ops = append(ops, GeneratedOperation{Definition: d.Definition, Args: d.Args, Items: d.Items, Media: d.Media, Service: svc, Spec: spec, bind: t.bind})
		}
	}

	return ops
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

	if passthrough, ok := any(&result).(*operations.Media); ok {
		*passthrough = media

		return result, nil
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

	if effect == operations.Trigger {
		result, err = operations.DecodeTriggerResult[R](spec.ID, data)
	} else {
		result, err = operations.DecodeResult[R](data)
	}

	var unread *operations.Unread
	if err != nil && !errors.As(err, &unread) {
		return result, unreadable(fmt.Sprintf("%s answered %s with JSON panda cannot read: %v", svc.Name, spec.ID, err))
	}

	return result, err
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
