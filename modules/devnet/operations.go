package devnet

import (
	"fmt"

	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
	"github.com/ethpandaops/panda/pkg/operations"
)

// GeneratedOperation is a service operation generated from specs/ with the
// registry operation that runs it.
type GeneratedOperation struct {
	*operations.Operation[operations.Body, operations.Media]

	Service serviceapi.Service
	Spec    serviceapi.Operation
}

var generated = generateOperations()

func generateOperations() []GeneratedOperation {
	var ops []GeneratedOperation

	for _, svc := range Services {
		for _, op := range svc.Operations {
			effect := operations.Read
			if op.Trigger() {
				effect = operations.Trigger
			}

			ops = append(ops, GeneratedOperation{
				Operation: &operations.Operation[operations.Body, operations.Media]{Definition: operations.Definition{
					ID:      op.ID,
					Summary: fmt.Sprintf("%s (%s, the devnet %s)", op.Summary, svc.Name, svc.Title),
					Effect:  effect,
					Needs:   operations.NeedsFeature(svc.Name),
					Agent:   true,
				}},
				Service: svc,
				Spec:    op,
			})
		}
	}

	return ops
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
