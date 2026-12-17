package operations

type TracoorListArtifactsArgs struct {
	Network                 string  `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Artifact                string  `json:"artifact" required:"true" enum:"beacon_state,beacon_block,beacon_bad_block,beacon_bad_blob,execution_block_trace,execution_bad_block" description:"Artifact type: beacon states, beacon blocks, invalid (bad) beacon blocks, invalid beacon blobs, execution block traces, invalid execution blocks"`
	Node                    string  `json:"node,omitempty" description:"Only captures from this node name"`
	NodeVersion             string  `json:"node_version,omitempty" description:"Only captures from this client version string"`
	Before                  string  `json:"before,omitempty" description:"Only captures fetched at or before this RFC 3339 time"`
	After                   string  `json:"after,omitempty" description:"Only captures fetched at or after this RFC 3339 time"`
	BeaconImplementation    string  `json:"beacon_implementation,omitempty" description:"beacon_* artifacts only: consensus client, e.g. lighthouse"`
	Slot                    *uint64 `json:"slot,omitempty" description:"beacon_* artifacts only: slot"`
	Epoch                   *uint64 `json:"epoch,omitempty" description:"beacon_* artifacts only: epoch"`
	StateRoot               string  `json:"state_root,omitempty" description:"beacon_state only: state root"`
	BlockRoot               string  `json:"block_root,omitempty" description:"beacon_block, beacon_bad_block and beacon_bad_blob only: block root"`
	Index                   *uint64 `json:"index,omitempty" description:"beacon_bad_blob only: blob index"`
	ExecutionImplementation string  `json:"execution_implementation,omitempty" description:"execution_* artifacts only: execution client, e.g. geth"`
	BlockNumber             *uint64 `json:"block_number,omitempty" description:"execution_* artifacts only: block number"`
	BlockHash               string  `json:"block_hash,omitempty" description:"execution_* artifacts only: block hash"`
	BlockExtraData          string  `json:"block_extra_data,omitempty" description:"execution_bad_block only: block extra-data string"`
	ID                      string  `json:"id,omitempty" pattern:"^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$" description:"Capture id (a UUID); returns just that capture"`
	Limit                   uint64  `json:"limit,omitempty" description:"Maximum captures; defaults to 100"`
	Offset                  uint64  `json:"offset,omitempty" description:"Captures to skip; defaults to 0"`
	OrderBy                 string  `json:"order_by,omitempty" pattern:"^[a-z_]+( (ASC|DESC|asc|desc))?$" description:"Sort order as a column and direction, e.g. fetched_at ASC; Tracoor defaults to fetched_at DESC"`
}

type TracoorCountArtifactsArgs struct {
	Network                 string  `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Artifact                string  `json:"artifact" required:"true" enum:"beacon_state,beacon_block,beacon_bad_block,beacon_bad_blob,execution_block_trace,execution_bad_block" description:"Artifact type: beacon states, beacon blocks, invalid (bad) beacon blocks, invalid beacon blobs, execution block traces, invalid execution blocks"`
	Node                    string  `json:"node,omitempty" description:"Only captures from this node name"`
	NodeVersion             string  `json:"node_version,omitempty" description:"Only captures from this client version string"`
	Before                  string  `json:"before,omitempty" description:"Only captures fetched at or before this RFC 3339 time"`
	After                   string  `json:"after,omitempty" description:"Only captures fetched at or after this RFC 3339 time"`
	BeaconImplementation    string  `json:"beacon_implementation,omitempty" description:"beacon_* artifacts only: consensus client, e.g. lighthouse"`
	Slot                    *uint64 `json:"slot,omitempty" description:"beacon_* artifacts only: slot"`
	Epoch                   *uint64 `json:"epoch,omitempty" description:"beacon_* artifacts only: epoch"`
	StateRoot               string  `json:"state_root,omitempty" description:"beacon_state only: state root"`
	BlockRoot               string  `json:"block_root,omitempty" description:"beacon_block, beacon_bad_block and beacon_bad_blob only: block root"`
	Index                   *uint64 `json:"index,omitempty" description:"beacon_bad_blob only: blob index"`
	ExecutionImplementation string  `json:"execution_implementation,omitempty" description:"execution_* artifacts only: execution client, e.g. geth"`
	BlockNumber             *uint64 `json:"block_number,omitempty" description:"execution_* artifacts only: block number"`
	BlockHash               string  `json:"block_hash,omitempty" description:"execution_* artifacts only: block hash"`
	BlockExtraData          string  `json:"block_extra_data,omitempty" description:"execution_bad_block only: block extra-data string"`
}

type TracoorListUniqueValuesArgs struct {
	Network  string   `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Artifact string   `json:"artifact" required:"true" enum:"beacon_state,beacon_block,beacon_bad_block,beacon_bad_blob,execution_block_trace,execution_bad_block" description:"Artifact type: beacon states, beacon blocks, invalid (bad) beacon blocks, invalid beacon blobs, execution block traces, invalid execution blocks"`
	Fields   []string `json:"fields" required:"true" description:"Field names. beacon_state: node, slot, epoch, state_root, node_version, network, beacon_implementation. beacon_block and beacon_bad_block: the same with block_root instead of state_root. beacon_bad_blob: as beacon_block plus index. execution_block_trace: node, block_hash, block_number, network, node_version, execution_implementation. execution_bad_block: as execution_block_trace plus block_extra_data"`
}

type TracoorDownloadURLArgs struct {
	Network  string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Artifact string `json:"artifact" required:"true" enum:"beacon_state,beacon_block,beacon_bad_block,beacon_bad_blob,execution_block_trace,execution_bad_block" description:"Artifact type: beacon states, beacon blocks, invalid (bad) beacon blocks, invalid beacon blobs, execution block traces, invalid execution blocks"`
	ID       string `json:"id" required:"true" pattern:"^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$" description:"Capture id (a UUID) from tracoor.list_artifacts"`
}

type TracoorLinkArtifactArgs struct {
	Network  string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Artifact string `json:"artifact" required:"true" enum:"beacon_state,beacon_block,beacon_bad_block,beacon_bad_blob,execution_block_trace,execution_bad_block" description:"Artifact type: beacon states, beacon blocks, invalid (bad) beacon blocks, invalid beacon blobs, execution block traces, invalid execution blocks"`
	ID       string `json:"id,omitempty" pattern:"^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$" description:"Capture id (a UUID) from tracoor.list_artifacts; omit to link the listing"`
}

// TracoorConfig is a Tracoor instance's configuration as its get-config
// endpoint reports it.
type TracoorConfig struct {
	Config TracoorInstanceConfig `json:"config" required:"true" nullable:"true"`
}

type TracoorInstanceConfig struct {
	Ethereum TracoorEthereumConfig `json:"ethereum" required:"true" nullable:"true"`
}

type TracoorEthereumConfig struct {
	Config TracoorNetworkConfig `json:"config" required:"true" nullable:"true"`
	Tools  TracoorToolsConfig   `json:"tools" required:"true" nullable:"true"`
}

// TracoorNetworkConfig is the git location of the network config the
// instance's tools use.
type TracoorNetworkConfig struct {
	Repository string `json:"repository" required:"true"`
	Branch     string `json:"branch" required:"true"`
	Path       string `json:"path" required:"true"`
}

type TracoorToolsConfig struct {
	Ncli TracoorToolRepository `json:"ncli" required:"true" nullable:"true"`
	Lcli TracoorToolRepository `json:"lcli" required:"true" nullable:"true"`
	Zcli TracoorZcliConfig     `json:"zcli" required:"true" nullable:"true"`
}

type TracoorToolRepository struct {
	Repository string `json:"repository" required:"true"`
	Branch     string `json:"branch" required:"true"`
}

type TracoorZcliConfig struct {
	Fork string `json:"fork" required:"true"`
}

// TracoorCaptures are the captures of one artifact type that matched a
// listing, newest first unless order_by says otherwise.
type TracoorCaptures struct {
	Artifact string           `json:"artifact"`
	Captures []TracoorCapture `json:"captures"`
}

// TracoorCapture is one capture of any artifact type, with Tracoor's field
// names. 64-bit numbers are decimal strings, as Tracoor sends them. Fields of
// other artifact types, and times and hashes Tracoor does not know yet, are
// left out.
type TracoorCapture struct {
	ID                      string  `json:"id" required:"true"`
	Node                    string  `json:"node" required:"true"`
	FetchedAt               string  `json:"fetched_at" required:"true"`
	Network                 string  `json:"network" required:"true"`
	NodeVersion             string  `json:"node_version" required:"true"`
	BeaconImplementation    string  `json:"beacon_implementation,omitempty"`
	ExecutionImplementation string  `json:"execution_implementation,omitempty"`
	Slot                    string  `json:"slot,omitempty"`
	Epoch                   string  `json:"epoch,omitempty"`
	StateRoot               string  `json:"state_root,omitempty"`
	BlockRoot               string  `json:"block_root,omitempty"`
	Index                   string  `json:"index,omitempty"`
	BlockHash               string  `json:"block_hash,omitempty"`
	BlockNumber             string  `json:"block_number,omitempty"`
	BlockExtraData          string  `json:"block_extra_data,omitempty"`
	ContentHash             *string `json:"content_hash,omitempty"`
	VerifiedAt              *string `json:"verified_at,omitempty"`
	ContentMatchedAt        *string `json:"content_matched_at,omitempty"`
	AgreementCount          *uint32 `json:"agreement_count,omitempty"`
}

type TracoorCount struct {
	Artifact string `json:"artifact"`
	Count    uint64 `json:"count"`
}

// TracoorUniqueValues maps each requested field to its distinct values across
// captures. Numbers are decimal strings, as Tracoor sends them.
type TracoorUniqueValues map[string][]string
