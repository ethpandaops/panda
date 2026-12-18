package cli

import (
	"context"
	"sort"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

func formatBindingParams(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, k+"="+params[k])
	}

	return strings.Join(pairs, ", ")
}

func listDatasources(ctx context.Context, filterType string) (operations.Datasources, error) {
	res, err := call(ctx, operations.DatasourcesList, operations.DatasourcesListArgs{Type: filterType})

	return res.value, err
}
