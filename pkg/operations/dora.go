package operations

type DoraGetValidatorArgs struct {
	Network       string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	IndexOrPubkey string `json:"index_or_pubkey" required:"true" pattern:"^([0-9]+|0x[0-9a-fA-F]{96})$" description:"Validator index, or its 0x-prefixed public key, as a string"`
}

// DoraValidator is one validator as Dora's /api/v1/validator endpoint reports
// it, with Dora's field names. Epochs Dora has not reached, such as the exit
// epoch of an active validator, are 2^64-1.
type DoraValidator struct {
	Index                      uint64 `json:"validatorindex"`
	Pubkey                     string `json:"pubkey"`
	Name                       string `json:"name"`
	Status                     string `json:"status"`
	Online                     bool   `json:"isonline"`
	Slashed                    bool   `json:"slashed"`
	Balance                    uint64 `json:"balance"`
	EffectiveBalance           uint64 `json:"effectivebalance"`
	ActivationEligibilityEpoch uint64 `json:"activationeligibilityepoch"`
	ActivationEpoch            uint64 `json:"activationepoch"`
	ExitEpoch                  uint64 `json:"exitepoch"`
	WithdrawableEpoch          uint64 `json:"withdrawableepoch"`
	WithdrawalCredentials      string `json:"withdrawalcredentials"`
}
