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
