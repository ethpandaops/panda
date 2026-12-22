package operations

type NetworkListArgs struct {
	Active      *bool `json:"active,omitempty" description:"Only active networks; defaults to true"`
	DevnetsOnly bool  `json:"devnets_only,omitempty" description:"Only devnets"`
}

type NetworkGetArgs struct {
	Network string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
}

type NetworkGroupArgs struct {
	Group string `json:"group" required:"true" description:"Devnet group name from network.list's groups, e.g. fusaka"`
}

// NetworkSummary is one network as Cartographoor lists it. DevnetGroup is set
// for devnets, which Cartographoor groups by their repository.
type NetworkSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ChainID     uint64 `json:"chain_id,omitempty"`
	Status      string `json:"status"`
	IsDevnet    bool   `json:"is_devnet"`
	DevnetGroup string `json:"devnet_group,omitempty"`
}

type Networks struct {
	Networks           []NetworkSummary    `json:"networks"`
	Groups             []string            `json:"groups"`
	ActiveDevnetGroups map[string][]string `json:"active_devnet_groups"`
}

type DevnetGroup struct {
	Group    string           `json:"group"`
	Networks []NetworkSummary `json:"networks"`
}

// Network is one network's configuration from Cartographoor.
type Network struct {
	ID               string                `json:"id"`
	Name             string                `json:"name"`
	ChainID          uint64                `json:"chain_id,omitempty"`
	Status           string                `json:"status"`
	IsDevnet         bool                  `json:"is_devnet"`
	DevnetGroup      string                `json:"devnet_group,omitempty"`
	Description      string                `json:"description,omitempty"`
	Repository       string                `json:"repository,omitempty"`
	GenesisTime      uint64                `json:"genesis_time,omitempty"`
	GenesisDelay     uint64                `json:"genesis_delay,omitempty"`
	Forks            *NetworkForks         `json:"forks,omitempty"`
	Clients          []NetworkImage        `json:"clients,omitempty"`
	Tools            []NetworkImage        `json:"tools,omitempty"`
	Endpoints        map[string]string     `json:"endpoints,omitempty"`
	BlobSchedule     []NetworkBlobSchedule `json:"blob_schedule,omitempty"`
	Links            []NetworkLink         `json:"links,omitempty"`
	NodeInventoryURL string                `json:"node_inventory_url,omitempty"`
	HiveURL          string                `json:"hive_url,omitempty"`
}

type NetworkForks struct {
	Consensus map[string]NetworkConsensusFork `json:"consensus,omitempty"`
	Execution map[string]NetworkExecutionFork `json:"execution,omitempty"`
}

type NetworkConsensusFork struct {
	Epoch             uint64            `json:"epoch"`
	Timestamp         uint64            `json:"timestamp,omitempty"`
	MinClientVersions map[string]string `json:"min_client_versions,omitempty"`
}

type NetworkExecutionFork struct {
	Block     uint64 `json:"block"`
	Timestamp uint64 `json:"timestamp,omitempty"`
}

type NetworkImage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type NetworkBlobSchedule struct {
	Epoch            uint64 `json:"epoch"`
	Timestamp        uint64 `json:"timestamp,omitempty"`
	MaxBlobsPerBlock uint64 `json:"maxBlobsPerBlock"`
}

type NetworkLink struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}
