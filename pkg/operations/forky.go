package operations

import (
	"encoding/json"
	"time"
)

// ForkyFilterArgs filters Forky's fork choice snapshot (frame) metadata. Every
// filter is optional; a listing without slot or after can time out.
type ForkyFilterArgs struct {
	Network         string   `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Node            string   `json:"node,omitempty" description:"Only frames from this node name"`
	Slot            *uint64  `json:"slot,omitempty" description:"Only frames captured at this wall-clock slot"`
	Epoch           *uint64  `json:"epoch,omitempty" description:"Only frames captured in this wall-clock epoch"`
	Labels          []string `json:"labels,omitempty" description:"Label strings; only frames carrying all of them"`
	ConsensusClient string   `json:"consensus_client,omitempty" description:"Only frames from this consensus client, e.g. lighthouse"`
	EventSource     string   `json:"event_source,omitempty" description:"Only frames from this source: beacon_node, xatu_polling or xatu_reorg_event"`
	Before          string   `json:"before,omitempty" description:"Only frames fetched at or before this RFC 3339 time"`
	After           string   `json:"after,omitempty" description:"Only frames fetched at or after this RFC 3339 time; set it or slot, as unfiltered listings can time out"`
	Offset          uint64   `json:"offset,omitempty" description:"Rows to skip; defaults to 0"`
	Limit           uint64   `json:"limit,omitempty" description:"Maximum rows; defaults to 100"`
}

type ForkyFrameArgs struct {
	Network string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	FrameID string `json:"frame_id" required:"true" pattern:"^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$" description:"Frame id (a UUID) from forky.list_frames"`
}

type ForkyLinkNodeArgs struct {
	Network string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Node    string `json:"node" required:"true" description:"Node name from forky.list_nodes; may contain /"`
}

// ForkyNow is a network's wall-clock slot and epoch.
type ForkyNow struct {
	Slot  uint64 `json:"slot" required:"true"`
	Epoch uint64 `json:"epoch" required:"true"`
}

type ForkySpec struct {
	NetworkName string         `json:"network_name" required:"true"`
	Spec        ForkyChainSpec `json:"spec" required:"true"`
}

type ForkyChainSpec struct {
	SecondsPerSlot uint64    `json:"seconds_per_slot" required:"true"`
	SlotsPerEpoch  uint64    `json:"slots_per_epoch" required:"true"`
	GenesisTime    time.Time `json:"genesis_time" required:"true"`
}

// ForkyFrameMetadata describes one fork choice snapshot (frame).
type ForkyFrameMetadata struct {
	ID              string    `json:"id" required:"true"`
	Node            string    `json:"node" required:"true"`
	FetchedAt       time.Time `json:"fetched_at" required:"true"`
	WallClockSlot   uint64    `json:"wall_clock_slot" required:"true"`
	WallClockEpoch  uint64    `json:"wall_clock_epoch" required:"true"`
	Labels          []string  `json:"labels" required:"true"`
	ConsensusClient string    `json:"consensus_client" required:"true"`
	EventSource     string    `json:"event_source" required:"true"`
}

// ForkyFrames is a page of frame metadata; Total counts every frame that
// matches the filter.
type ForkyFrames struct {
	Frames []ForkyFrameMetadata `json:"frames" required:"true"`
	Total  uint64               `json:"total"`
}

type ForkyNodes struct {
	Nodes []string `json:"nodes" required:"true"`
	Total uint64   `json:"total"`
}

type ForkySlots struct {
	Slots []uint64 `json:"slots" required:"true"`
	Total uint64   `json:"total"`
}

type ForkyEpochs struct {
	Epochs []uint64 `json:"epochs" required:"true"`
	Total  uint64   `json:"total"`
}

type ForkyLabels struct {
	Labels []string `json:"labels" required:"true"`
	Total  uint64   `json:"total"`
}

// ForkyFrame is a fork choice snapshot: its metadata and the beacon node's
// fork choice dump.
type ForkyFrame struct {
	Metadata ForkyFrameMetadata `json:"metadata" required:"true"`
	Data     ForkyForkChoice    `json:"data" required:"true"`
}

// ForkyForkChoice is a beacon node's fork choice dump. ExtraData holds the
// client-specific values of its fork choice store.
type ForkyForkChoice struct {
	JustifiedCheckpoint ForkyCheckpoint            `json:"justified_checkpoint" required:"true"`
	FinalizedCheckpoint ForkyCheckpoint            `json:"finalized_checkpoint" required:"true"`
	ForkChoiceNodes     []ForkyForkChoiceNode      `json:"fork_choice_nodes" required:"true"`
	ExtraData           map[string]json.RawMessage `json:"extra_data,omitempty"`
}

type ForkyCheckpoint struct {
	Epoch string `json:"epoch" required:"true"`
	Root  string `json:"root" required:"true"`
}

// ForkyForkChoiceNode is a fork choice node. Numbers are decimal strings, as
// the beacon API sends them. Post-Gloas a block has a pending, an empty and a
// full node, told apart by payload_status.
type ForkyForkChoiceNode struct {
	Slot                            string                     `json:"slot" required:"true"`
	BlockRoot                       string                     `json:"block_root" required:"true"`
	ParentRoot                      string                     `json:"parent_root" required:"true"`
	JustifiedEpoch                  string                     `json:"justified_epoch,omitempty"`
	FinalizedEpoch                  string                     `json:"finalized_epoch,omitempty"`
	Weight                          string                     `json:"weight" required:"true"`
	Validity                        string                     `json:"validity" required:"true"`
	ExecutionBlockHash              string                     `json:"execution_block_hash" required:"true"`
	PayloadStatus                   string                     `json:"payload_status,omitempty"`
	ParentPayloadStatus             string                     `json:"parent_payload_status,omitempty"`
	PayloadAttesterCount            string                     `json:"payload_attester_count,omitempty"`
	PayloadAvailabilityYesCount     string                     `json:"payload_availability_yes_count,omitempty"`
	PayloadDataAvailabilityYesCount string                     `json:"payload_data_availability_yes_count,omitempty"`
	ExtraData                       map[string]json.RawMessage `json:"extra_data,omitempty"`
}
