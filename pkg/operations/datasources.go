package operations

import "github.com/ethpandaops/panda/pkg/types"

type DatasourcesListArgs struct {
	Type string `json:"type,omitempty" description:"Only datasources of this type, e.g. clickhouse, prometheus, ethnode or benchmarkoor"`
}

// Datasources lists the datasources the caller can use, as the proxies that
// own them advertise them.
type Datasources struct {
	Datasources []types.DatasourceInfo `json:"datasources" required:"true"`
}
