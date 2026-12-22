package operations

type EthNodeListNetworksArgs struct{}

type EthNodeArgs struct {
	Network  string `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
}

type EthNodeHeaderArgs struct {
	Network  string `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
	Slot     string `json:"slot,omitempty" pattern:"^(head|genesis|finalized|[0-9]+|0x[0-9a-fA-F]{64})$" description:"Block id as a string: slot number, 0x block root, head, finalized or genesis; defaults to head"`
}

type EthNodeFinalityArgs struct {
	Network  string `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
	StateID  string `json:"state_id,omitempty" pattern:"^(head|genesis|finalized|justified|[0-9]+|0x[0-9a-fA-F]{64})$" description:"State id: slot number, 0x state root, head, finalized, justified or genesis; defaults to head"`
}

type EthNodeBlockArgs struct {
	Network  string `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
	Block    string `json:"block,omitempty" pattern:"^(0x[0-9a-fA-F]+|latest|earliest|pending|safe|finalized)$" description:"0x-prefixed hex block number, or latest, earliest, pending, safe or finalized; defaults to latest. Decimal numbers are refused"`
	FullTx   bool   `json:"full_tx,omitempty" description:"true for full transaction objects instead of hashes; must be a JSON boolean"`
}

type EthNodeBeaconGetArgs struct {
	Network  string         `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string         `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
	Path     string         `json:"path" required:"true" description:"Beacon API path, e.g. /eth/v1/beacon/states/head/validators/0"`
	Params   map[string]any `json:"params,omitempty" description:"Query parameters as {name: value}; each value is sent as a single string"`
}

type EthNodeBeaconPostArgs struct {
	Network  string `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
	Path     string `json:"path" required:"true" description:"Beacon API path, e.g. /eth/v1/beacon/pool/attestations"`
	Body     any    `json:"body,omitempty" description:"JSON request body"`
}

type EthNodeExecutionRPCArgs struct {
	Network  string `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
	Method   string `json:"method" required:"true" description:"Read-only JSON-RPC method, e.g. eth_getBalance, eth_call, eth_getTransactionReceipt, debug_traceTransaction"`
	Params   []any  `json:"params,omitempty" description:"JSON-RPC params in order, e.g. [\"0xabc...\", \"latest\"]"`
}

// EthNodeNetworks lists the networks whose nodes panda can reach.
type EthNodeNetworks struct {
	Networks []EthNodeNetwork `json:"networks"`
}

type EthNodeNetwork struct {
	Name string `json:"name"`
}

// BeaconNodeHealth is the HTTP status a beacon node answered
// /eth/v1/node/health with: 200 ready, 206 syncing, 503 not ready.
type BeaconNodeHealth struct {
	StatusCode int `json:"status_code"`
}
