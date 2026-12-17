package operations

type BlockArchiveDownloadSSZArgs struct {
	Network   string `json:"network" required:"true" pattern:"^[A-Za-z0-9_-]{1,64}$" description:"Network name from block_archive.list_networks"`
	Slot      uint64 `json:"slot" required:"true" description:"Slot number, non-negative"`
	BlockRoot string `json:"block_root" required:"true" pattern:"^0x[0-9a-fA-F]{64}$" description:"Block root: 0x followed by 64 hex characters, e.g. from ClickHouse canonical_beacon_block"`
}
