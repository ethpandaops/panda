package operations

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
