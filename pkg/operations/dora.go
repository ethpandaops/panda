package operations

type DoraGetValidatorArgs struct {
	Network       string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	IndexOrPubkey string `json:"index_or_pubkey" required:"true" pattern:"^([0-9]+|0x[0-9a-fA-F]{96})$" description:"Validator index, or its 0x-prefixed public key, as a string"`
}

type DoraGetValidatorsArgs struct {
	Network string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Limit   uint64 `json:"limit,omitempty" description:"Maximum validators; defaults to 100, Dora caps it at 1000"`
	Status  string `json:"status,omitempty" pattern:"^[a-z_]+(,[a-z_]+)*$" description:"Comma-separated validator statuses, e.g. active_ongoing,exited_slashed (pending_initialized, pending_queued, active_ongoing, active_exiting, active_slashed, exited_unslashed, exited_slashed, withdrawal_possible, withdrawal_done)"`
}

type DoraSlotArgs struct {
	Network    string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	SlotOrHash string `json:"slot_or_hash" required:"true" pattern:"^([0-9]+|0x[0-9a-fA-F]{64})$" description:"Slot number, or its 0x-prefixed block root, as a string"`
}

type DoraGetEpochArgs struct {
	Network string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Epoch   string `json:"epoch" required:"true" pattern:"^([0-9]+|latest|finalized)$" description:"Epoch number as a string, or latest or finalized; query a completed epoch, as the head epoch is still filling"`
}

type DoraLinkEpochArgs struct {
	Network string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Epoch   string `json:"epoch" required:"true" pattern:"^[0-9]+$" description:"Epoch number, as a string"`
}

type DoraLinkAddressArgs struct {
	Network string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Address string `json:"address" required:"true" pattern:"^0x[0-9a-fA-F]{40}$" description:"0x-prefixed execution address"`
}

type DoraLinkBlockArgs struct {
	Network      string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	NumberOrHash string `json:"number_or_hash" required:"true" pattern:"^([0-9]+|0x[0-9a-fA-F]{64})$" description:"Execution block number, or its 0x-prefixed block hash, as a string"`
}
