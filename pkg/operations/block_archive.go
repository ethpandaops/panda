package operations

type BlockArchiveListNetworksArgs struct {
	Active *bool `json:"active,omitempty" description:"true for only networks the archiver is polling, false for only those it is not; omit for all"`
}

type BlockArchiveBlockArgs struct {
	Network   string `json:"network" required:"true" pattern:"^[A-Za-z0-9_-]{1,64}$" description:"Network name from block_archive.list_networks"`
	Slot      uint64 `json:"slot" required:"true" description:"Slot number, non-negative"`
	BlockRoot string `json:"block_root" required:"true" pattern:"^0x[0-9a-fA-F]{64}$" description:"Block root: 0x followed by 64 hex characters, e.g. from ClickHouse canonical_beacon_block"`
}

// BlockArchiveBlockLink holds the archive URL of a slot's directory and the SSZ
// download URL of one block in it.
type BlockArchiveBlockLink struct {
	URL         string `json:"url"`
	DownloadURL string `json:"download_url"`
}
