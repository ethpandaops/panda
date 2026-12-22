package operations

type CBTNetworkArgs struct {
	Network string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
}

type CBTListModelsArgs struct {
	Network  string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	Type     string `json:"type,omitempty" enum:"external,transformation" description:"Only models of this type"`
	Database string `json:"database,omitempty" description:"Only models in this database"`
	Search   string `json:"search,omitempty" description:"Only models whose id contains this text"`
}

type CBTListExternalModelsArgs struct {
	Network  string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	Database string `json:"database,omitempty" description:"Only models in this database"`
}

type CBTModelArgs struct {
	Network string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	ID      string `json:"id" required:"true" description:"Model id as database.table, e.g. mainnet.fct_block or default.canonical_beacon_block"`
}

type CBTExternalBoundsArgs struct {
	Network string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	ID      string `json:"id,omitempty" description:"External model id as database.table; omit for every external model"`
}

type CBTListTransformationsArgs struct {
	Network  string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	Database string `json:"database,omitempty" description:"Only models in this database"`
	Type     string `json:"type,omitempty" enum:"scheduled,incremental" description:"Only transformations of this type"`
	Status   string `json:"status,omitempty" enum:"success,failed,running,pending" description:"Only transformations whose last run has this status"`
}

type CBTTransformationsArgs struct {
	Network  string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	ID       string `json:"id,omitempty" description:"Transformation id as database.table; omit for every transformation"`
	Database string `json:"database,omitempty" description:"Only transformations in this database; ignored when id is set"`
}

type CBTDebugCoverageArgs struct {
	Network  string `json:"network" required:"true" description:"Network name from cbt.list_networks, e.g. mainnet"`
	ID       string `json:"id" required:"true" description:"Incremental transformation id as database.table"`
	Position uint64 `json:"position" required:"true" description:"Position in the model's interval unit: unix seconds for slot-based models, block number for block-based ones"`
}
