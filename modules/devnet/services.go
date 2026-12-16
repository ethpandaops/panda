package devnet

import (
	"fmt"
	"strings"

	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
	"github.com/ethpandaops/panda/pkg/types"
)

// OperationByID returns the generated operation with this id and its service.
func OperationByID(id string) (serviceapi.Service, serviceapi.Operation, bool) {
	for _, svc := range Services {
		for _, op := range svc.Operations {
			if op.ID == id {
				return svc, op, true
			}
		}
	}

	return serviceapi.Service{}, serviceapi.Operation{}, false
}

func commandExamples() map[string]types.ExampleCategory {
	categories := make(map[string]types.ExampleCategory, len(Services))

	for _, svc := range Services {
		category := types.ExampleCategory{
			Name: fmt.Sprintf("%s commands", svc.Name),
			Description: fmt.Sprintf("Every command of %s, the devnet %s, run on a devnet as you through the proxy relay: panda %s <network> <command>",
				svc.Name, svc.Title, svc.Name),
		}

		for _, op := range svc.Operations {
			category.Examples = append(category.Examples, types.Example{
				Name:        op.Summary,
				Description: commandDescription(op),
				Query:       op.Usage(svc.Name),
			})
		}

		categories["devnet_"+svc.Name+"_commands"] = category
	}

	return categories
}

func commandDescription(op serviceapi.Operation) string {
	parts := []string{op.Summary + "."}
	if op.Description != "" {
		parts = append(parts, op.Description)
	}

	var optional []string

	for _, p := range op.Params {
		if p.In != serviceapi.InPath && !p.Required {
			optional = append(optional, "--"+p.Flag())
		}
	}

	if len(optional) > 0 {
		parts = append(parts, "Optional flags: "+strings.Join(optional, ", ")+".")
	}

	if op.Trigger() {
		parts = append(parts, "Changes the devnet; needs your devnet grants.")
	}

	return strings.Join(parts, " ")
}
