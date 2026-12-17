package operations

import "github.com/ethpandaops/panda/pkg/types"

type SpecsGetConstantArgs struct {
	Name string `json:"name" required:"true" description:"Constant name, e.g. SLOTS_PER_EPOCH"`
	Fork string `json:"fork,omitempty" description:"Fork name; defaults to the latest fork that sets it"`
}

type SpecsListConstantsArgs struct {
	Prefix string `json:"prefix,omitempty" description:"Name prefix filter"`
	Fork   string `json:"fork,omitempty" description:"Only constants of this fork; defaults to every fork"`
}

type SpecsGetSpecArgs struct {
	Topic string `json:"topic" required:"true" description:"Spec topic, e.g. beacon-chain or fork-choice"`
	Fork  string `json:"fork" required:"true" description:"Fork name, e.g. phase0, deneb or electra"`
}

type SpecConstants struct {
	Constants []types.SpecConstant `json:"constants" required:"true"`
	Count     int                  `json:"count" required:"true"`
}
