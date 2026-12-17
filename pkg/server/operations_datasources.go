package server

import (
	"context"
	"net/http"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/types"
)

func (s *service) datasourceBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.DatasourcesList, s.datasourcesList),
	}
}

func (s *service) datasourcesList(ctx context.Context, args operations.DatasourcesListArgs) (operations.Datasources, error) {
	view, err := s.view(ctx)
	if err != nil {
		return operations.Datasources{}, operations.NewError(http.StatusBadGateway, err.Error())
	}

	listed := view.datasources
	if typ := strings.TrimSpace(args.Type); typ != "" {
		listed = view.ofType(typ)
	}

	if listed == nil {
		listed = []types.DatasourceInfo{}
	}

	return operations.Datasources{Datasources: listed}, nil
}
