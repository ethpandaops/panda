package server

import (
	"context"
	"net/http"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/types"
)

const specsUnavailable = "consensus specs not available"

func (s *service) specsBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.SpecsGetConstant, s.specsGetConstant),
		operations.Bind(operations.SpecsListConstants, s.specsListConstants),
		operations.Bind(operations.SpecsGetSpec, s.specsGetSpec),
	}
}

func (s *service) specsGetConstant(_ context.Context, args operations.SpecsGetConstantArgs) (types.SpecConstant, error) {
	if s.specsRegistry == nil {
		return types.SpecConstant{}, operations.NewError(http.StatusServiceUnavailable, specsUnavailable)
	}

	constant, found := s.specsRegistry.GetConstant(args.Name, args.Fork)
	if !found {
		return types.SpecConstant{}, operations.NewError(http.StatusNotFound, "constant not found: "+args.Name)
	}

	return constant, nil
}

func (s *service) specsListConstants(_ context.Context, args operations.SpecsListConstantsArgs) (operations.SpecConstants, error) {
	if s.specsRegistry == nil {
		return operations.SpecConstants{}, operations.NewError(http.StatusServiceUnavailable, specsUnavailable)
	}

	prefix := strings.ToUpper(args.Prefix)
	constants := []types.SpecConstant{}

	for _, c := range s.specsRegistry.AllConstants() {
		if args.Fork != "" && c.Fork != args.Fork {
			continue
		}

		if prefix != "" && !strings.HasPrefix(strings.ToUpper(c.Name), prefix) {
			continue
		}

		constants = append(constants, c)
	}

	return operations.SpecConstants{Constants: constants, Count: len(constants)}, nil
}

func (s *service) specsGetSpec(_ context.Context, args operations.SpecsGetSpecArgs) (types.ConsensusSpec, error) {
	if s.specsRegistry == nil {
		return types.ConsensusSpec{}, operations.NewError(http.StatusServiceUnavailable, specsUnavailable)
	}

	spec, found := s.specsRegistry.GetSpec(args.Fork, args.Topic)
	if !found {
		return types.ConsensusSpec{}, operations.NewError(http.StatusNotFound, "spec not found: "+args.Fork+"/"+args.Topic)
	}

	return spec, nil
}
