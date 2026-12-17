package operations

type DoraGetValidatorArgs struct {
	Network       string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	IndexOrPubkey string `json:"index_or_pubkey" required:"true" pattern:"^([0-9]+|0x[0-9a-fA-F]{96})$" description:"Validator index, or its 0x-prefixed public key, as a string"`
}

// DoraValidator is one validator as Dora's /api/v1/validator endpoint reports
// it, with Dora's field names. Dora always sends every field, so each is
// required. Epochs Dora has not reached, such as the exit epoch of an active
// validator, are 2^64-1.
type DoraValidator struct {
	Index                      uint64 `json:"validatorindex" required:"true"`
	Pubkey                     string `json:"pubkey" required:"true"`
	Name                       string `json:"name" required:"true"`
	Status                     string `json:"status" required:"true"`
	Online                     bool   `json:"isonline" required:"true"`
	Slashed                    bool   `json:"slashed" required:"true"`
	Balance                    uint64 `json:"balance" required:"true"`
	EffectiveBalance           uint64 `json:"effectivebalance" required:"true"`
	ActivationEligibilityEpoch uint64 `json:"activationeligibilityepoch" required:"true"`
	ActivationEpoch            uint64 `json:"activationepoch" required:"true"`
	ExitEpoch                  uint64 `json:"exitepoch" required:"true"`
	WithdrawableEpoch          uint64 `json:"withdrawableepoch" required:"true"`
	WithdrawalCredentials      string `json:"withdrawalcredentials" required:"true"`
}

type DoraGetValidatorsArgs struct {
	Network string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Limit   uint64 `json:"limit,omitempty" description:"Maximum validators; defaults to 100, Dora caps it at 1000"`
	Status  string `json:"status,omitempty" pattern:"^[a-z_]+(,[a-z_]+)*$" description:"Comma-separated validator statuses, e.g. active_ongoing,exited_slashed (pending_initialized, pending_queued, active_ongoing, active_exiting, active_slashed, exited_unslashed, exited_slashed, withdrawal_possible, withdrawal_done)"`
}

// DoraValidators is the first page of Dora's /api/v1/validators listing.
type DoraValidators struct {
	Validators     []DoraValidatorEntry `json:"validators" required:"true"`
	Count          uint64               `json:"count" required:"true"`
	TotalCount     uint64               `json:"total_count" required:"true"`
	PageIndex      uint64               `json:"page_index" required:"true"`
	TotalPages     uint64               `json:"total_pages" required:"true"`
	FirstValidator uint64               `json:"first_validator" required:"true"`
	LastValidator  uint64               `json:"last_validator" required:"true"`
	CurrentEpoch   uint64               `json:"current_epoch" required:"true"`
	FinalizedEpoch uint64               `json:"finalized_epoch" required:"true"`
}

// DoraValidatorEntry is a validator in Dora's listing. Dora leaves out the
// fields tagged omitempty when they are zero.
type DoraValidatorEntry struct {
	Index                 uint64 `json:"index" required:"true"`
	Name                  string `json:"name,omitempty"`
	PublicKey             string `json:"public_key" required:"true"`
	Balance               uint64 `json:"balance" required:"true"`
	EffectiveBalance      uint64 `json:"effective_balance" required:"true"`
	Status                string `json:"status" required:"true"`
	ActivationEpoch       uint64 `json:"activation_epoch,omitempty"`
	ActivationTime        int64  `json:"activation_time,omitempty"`
	ExitEpoch             uint64 `json:"exit_epoch,omitempty"`
	ExitTime              int64  `json:"exit_time,omitempty"`
	Slashed               bool   `json:"slashed" required:"true"`
	WithdrawableEpoch     uint64 `json:"withdrawable_epoch" required:"true"`
	WithdrawalAddress     string `json:"withdrawal_address,omitempty"`
	WithdrawalCredentials string `json:"withdrawal_credentials" required:"true"`
	ValidatorLiveness     uint8  `json:"validator_liveness,omitempty"`
	ValidatorLivenessMax  uint8  `json:"validator_liveness_max,omitempty"`
}

type DoraSlotArgs struct {
	Network    string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	SlotOrHash string `json:"slot_or_hash" required:"true" pattern:"^([0-9]+|0x[0-9a-fA-F]{64})$" description:"Slot number, or its 0x-prefixed block root, as a string"`
}

// DoraSlot is a slot as Dora's /api/v1/slot endpoint reports it. A slot
// without a block has status Missing and zeros for the block's fields.
type DoraSlot struct {
	AttestationsCount          uint64  `json:"attestationscount" required:"true"`
	AttesterSlashingsCount     uint64  `json:"attesterslashingscount" required:"true"`
	BlockRoot                  string  `json:"blockroot" required:"true"`
	DepositsCount              uint64  `json:"depositscount" required:"true"`
	Epoch                      uint64  `json:"epoch" required:"true"`
	ExecBaseFeePerGas          uint64  `json:"exec_base_fee_per_gas" required:"true"`
	ExecBlockHash              string  `json:"exec_block_hash" required:"true"`
	ExecBlockNumber            uint64  `json:"exec_block_number" required:"true"`
	ExecExtraData              string  `json:"exec_extra_data" required:"true"`
	ExecFeeRecipient           string  `json:"exec_fee_recipient" required:"true"`
	ExecGasLimit               uint64  `json:"exec_gas_limit" required:"true"`
	ExecGasUsed                uint64  `json:"exec_gas_used" required:"true"`
	ExecTransactionsCount      uint64  `json:"exec_transactions_count" required:"true"`
	Graffiti                   string  `json:"graffiti" required:"true"`
	GraffitiText               string  `json:"graffiti_text" required:"true"`
	ParentRoot                 string  `json:"parentroot" required:"true"`
	Proposer                   uint64  `json:"proposer" required:"true"`
	ProposerSlashingsCount     uint64  `json:"proposerslashingscount" required:"true"`
	Slot                       uint64  `json:"slot" required:"true"`
	StateRoot                  string  `json:"stateroot" required:"true"`
	Status                     string  `json:"status" required:"true"`
	SyncAggregateParticipation float64 `json:"syncaggregate_participation" required:"true"`
	VoluntaryExitsCount        uint64  `json:"voluntaryexitscount" required:"true"`
	WithdrawalCount            uint64  `json:"withdrawalcount" required:"true"`
	BlobCount                  uint64  `json:"blob_count" required:"true"`
}

type DoraGetEpochArgs struct {
	Network string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Epoch   string `json:"epoch" required:"true" pattern:"^([0-9]+|latest|finalized)$" description:"Epoch number as a string, or latest or finalized; query a completed epoch, as the head epoch is still filling"`
}

// DoraEpoch is an epoch summary as Dora's /api/v1/epoch endpoint reports it.
type DoraEpoch struct {
	Epoch                   uint64  `json:"epoch" required:"true"`
	Ts                      uint64  `json:"ts" required:"true"`
	AttestationsCount       uint64  `json:"attestationscount" required:"true"`
	AttesterSlashingsCount  uint64  `json:"attesterslashingscount" required:"true"`
	AverageValidatorBalance uint64  `json:"averagevalidatorbalance" required:"true"`
	BlocksCount             uint64  `json:"blockscount" required:"true"`
	DepositsCount           uint64  `json:"depositscount" required:"true"`
	EligibleEther           uint64  `json:"eligibleether" required:"true"`
	Finalized               bool    `json:"finalized" required:"true"`
	GlobalParticipationRate uint64  `json:"globalparticipationrate" required:"true"`
	MissedBlocks            uint64  `json:"missedblocks" required:"true"`
	OrphanedBlocks          uint64  `json:"orphanedblocks" required:"true"`
	ProposedBlocks          uint64  `json:"proposedblocks" required:"true"`
	ProposedPayloads        *uint64 `json:"proposedpayloads,omitempty"`
	MissedPayloads          *uint64 `json:"missedpayloads,omitempty"`
	ProposerSlashingsCount  uint64  `json:"proposerslashingscount" required:"true"`
	ScheduledBlocks         uint64  `json:"scheduledblocks" required:"true"`
	TotalValidatorBalance   uint64  `json:"totalvalidatorbalance" required:"true"`
	ValidatorsCount         uint64  `json:"validatorscount" required:"true"`
	VoluntaryExitsCount     uint64  `json:"voluntaryexitscount" required:"true"`
	VotedEther              uint64  `json:"votedether" required:"true"`
	RewardsExported         uint64  `json:"rewards_exported" required:"true"`
	WithdrawalCount         uint64  `json:"withdrawalcount" required:"true"`
}

// DoraNetworkOverview is Dora's /api/v1/network/overview with the first slots
// of the current and finalized epochs added. Dora leaves out the sections
// tagged omitempty when it has no data for them.
type DoraNetworkOverview struct {
	NetworkInfo             *DoraNetworkInfo     `json:"network_info" required:"true"`
	CurrentState            *DoraCurrentState    `json:"current_state" required:"true"`
	Checkpoints             *DoraCheckpoints     `json:"checkpoints" required:"true"`
	ValidatorStats          *DoraValidatorStats  `json:"validator_stats" required:"true"`
	QueueStats              *DoraQueueStats      `json:"queue_stats,omitempty"`
	Forks                   []DoraFork           `json:"forks" required:"true"`
	IsSynced                bool                 `json:"is_synced" required:"true"`
	CurrentSlot             uint64               `json:"current_slot" required:"true"`
	CurrentEpoch            uint64               `json:"current_epoch" required:"true"`
	CurrentEpochStartSlot   uint64               `json:"current_epoch_start_slot"`
	FinalizedEpoch          uint64               `json:"finalized_epoch" required:"true"`
	FinalizedEpochStartSlot uint64               `json:"finalized_epoch_start_slot"`
	EpochsSinceFinality     uint64               `json:"epochs_since_finality" required:"true"`
	Finalizing              bool                 `json:"finalizing" required:"true"`
	ActiveValidatorCount    uint64               `json:"active_validator_count" required:"true"`
	TotalValidatorCount     uint64               `json:"total_validator_count" required:"true"`
	PendingValidatorCount   uint64               `json:"pending_validator_count" required:"true"`
	ExitedValidatorCount    uint64               `json:"exited_validator_count" required:"true"`
	DataQualityWarnings     []string             `json:"data_quality_warnings" required:"true"`
	Participation           *DoraParticipation   `json:"participation,omitempty"`
	RawAggregates           *DoraRawAggregates   `json:"raw_aggregates,omitempty"`
	Metadata                DoraOverviewMetadata `json:"metadata" required:"true"`
}

type DoraNetworkInfo struct {
	NetworkName           string `json:"network_name" required:"true"`
	ConfigName            string `json:"config_name" required:"true"`
	DepositContract       string `json:"deposit_contract" required:"true"`
	WithdrawalContract    string `json:"withdrawal_contract" required:"true"`
	ConsolidationContract string `json:"consolidation_contract" required:"true"`
	GenesisTime           int64  `json:"genesis_time" required:"true"`
	GenesisRoot           string `json:"genesis_root" required:"true"`
	GenesisValidatorsRoot string `json:"genesis_validators_root" required:"true"`
}

type DoraCurrentState struct {
	CurrentSlot          uint64  `json:"current_slot" required:"true"`
	CurrentEpoch         uint64  `json:"current_epoch" required:"true"`
	CurrentEpochProgress float64 `json:"current_epoch_progress" required:"true"`
	SlotsPerEpoch        uint64  `json:"slots_per_epoch" required:"true"`
	SlotDurationMs       uint64  `json:"slot_duration_ms" required:"true"`
	EpochDurationMs      uint64  `json:"epoch_duration_ms" required:"true"`
}

type DoraCheckpoints struct {
	FinalizedEpoch int64  `json:"finalized_epoch" required:"true"`
	FinalizedRoot  string `json:"finalized_root,omitempty"`
	JustifiedEpoch int64  `json:"justified_epoch" required:"true"`
	JustifiedRoot  string `json:"justified_root,omitempty"`
}

type DoraValidatorStats struct {
	TotalBalance         uint64 `json:"total_balance" required:"true"`
	TotalActiveBalance   uint64 `json:"total_active_balance" required:"true"`
	ActiveValidatorCount uint64 `json:"active_validator_count" required:"true"`
	AverageBalance       uint64 `json:"average_balance" required:"true"`
	TotalEligibleEther   uint64 `json:"total_eligible_ether" required:"true"`
}

type DoraQueueStats struct {
	EnteringValidatorCount uint64 `json:"entering_validator_count" required:"true"`
	ExitingValidatorCount  uint64 `json:"exiting_validator_count" required:"true"`
	EnteringEtherAmount    uint64 `json:"entering_ether_amount" required:"true"`
	EtherChurnPerDay       uint64 `json:"ether_churn_per_day" required:"true"`
	DepositEstimatedTime   uint64 `json:"deposit_estimated_time" required:"true"`
	ExitEstimatedTime      uint64 `json:"exit_estimated_time" required:"true"`
}

// DoraFork is a consensus, blob parameter (BPO) or execution-only fork. BPO
// forks have no version and set max_blobs_per_block.
type DoraFork struct {
	Name             string  `json:"name" required:"true"`
	Version          *string `json:"version,omitempty"`
	Epoch            uint64  `json:"epoch" required:"true"`
	Active           bool    `json:"active" required:"true"`
	Scheduled        bool    `json:"scheduled" required:"true"`
	Time             int64   `json:"time,omitempty"`
	Type             string  `json:"type" required:"true"`
	ForkDigest       string  `json:"fork_digest" required:"true"`
	MaxBlobsPerBlock *uint64 `json:"max_blobs_per_block,omitempty"`
}

// DoraParticipation is the current epoch's participation; Rate is null when
// Dora's attestation index is too incomplete to give one.
type DoraParticipation struct {
	Rate          *float64 `json:"rate" required:"true" nullable:"true"`
	Source        string   `json:"source" required:"true"`
	Complete      bool     `json:"complete" required:"true"`
	IndexedSlots  uint64   `json:"indexed_slots" required:"true"`
	ExpectedSlots uint64   `json:"expected_slots" required:"true"`
	Warning       string   `json:"warning,omitempty"`
}

type DoraRawAggregates struct {
	GlobalParticipationRate float64 `json:"globalparticipationrate" required:"true"`
	VoteParticipation       float64 `json:"vote_participation" required:"true"`
	AttestationsIndexed     uint64  `json:"attestations_indexed" required:"true"`
	IndexedSlots            uint64  `json:"indexed_slots" required:"true"`
	ExpectedSlots           uint64  `json:"expected_slots" required:"true"`
	Source                  string  `json:"source" required:"true"`
	Complete                bool    `json:"complete" required:"true"`
}

type DoraOverviewMetadata struct {
	SlotsPerEpoch uint64 `json:"slots_per_epoch" required:"true"`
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
