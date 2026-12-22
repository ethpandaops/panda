package resource

import (
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/types"
)

func GetQueryExamples(moduleReg *module.Registry) map[string]types.ExampleCategory {
	return moduleReg.Examples()
}
