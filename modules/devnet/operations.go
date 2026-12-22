package devnet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
	"github.com/ethpandaops/panda/pkg/operations"
)

// Relay sends a request to a devnet service.
type Relay func(ctx context.Context, network, service string, req serviceapi.Request) (operations.Media, error)

// Definitions returns the operations generated from the service specs.
func Definitions() []operations.Definition {
	var defs []operations.Definition

	for _, svc := range Services {
		for _, op := range svc.Operations {
			defs = append(defs, Definition(svc, op))
		}
	}

	return defs
}

// Definition describes op of svc. Anything but a GET is a trigger, and every
// operation needs the service's own feature, which the relay checks too.
func Definition(svc serviceapi.Service, op serviceapi.Operation) operations.Definition {
	d := operations.Definition{
		ID:      op.ID,
		Summary: fmt.Sprintf("%s (%s, the devnet %s)", op.Summary, svc.Name, svc.Title),
		Effect:  operations.Read,
		Needs:   operations.NeedsFeature(svc.Name),
		Agent:   true,
		Returns: operations.UpstreamAnswer,
		Args: []operations.Arg{{
			Name:        serviceapi.NetworkArg,
			Type:        "string",
			Required:    true,
			Positional:  true,
			Description: fmt.Sprintf("Devnet that runs %s; network.list with devnets_only lists devnets", svc.Name),
		}},
	}

	if op.Trigger() {
		d.Effect = operations.Trigger
	}

	if op.Returns != "" {
		d.Returns = "by the service's API spec: " + op.Returns
	}

	for _, p := range op.Params {
		d.Args = append(d.Args, operations.Arg{
			Name:        p.Name,
			Type:        p.Type,
			Items:       p.Items,
			Required:    p.Required,
			Positional:  p.In == serviceapi.InPath,
			Description: p.Description,
			Enum:        p.Enum,
			Flag:        p.Flag(),
		})
	}

	return d
}

// Bindings runs every generated operation through relay.
func Bindings(relay Relay) []operations.Binding {
	var bindings []operations.Binding

	for _, svc := range Services {
		for _, op := range svc.Operations {
			bindings = append(bindings, operations.BindArgs(Definition(svc, op), func(ctx context.Context, sent json.RawMessage) (operations.Media, error) {
				decoder := json.NewDecoder(bytes.NewReader(sent))
				decoder.UseNumber()

				var args map[string]any
				if err := decoder.Decode(&args); err != nil {
					return operations.Media{}, operations.NewError(http.StatusBadRequest, "args must be an object")
				}

				network, _ := args[serviceapi.NetworkArg].(string)
				if network == "" {
					return operations.Media{}, operations.NewError(http.StatusBadRequest, "network is required")
				}

				req, err := op.Request(args)
				if err != nil {
					return operations.Media{}, operations.NewError(http.StatusBadRequest, err.Error())
				}

				return relay(ctx, network, svc.Name, req)
			}))
		}
	}

	return bindings
}
