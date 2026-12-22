package operations

import "time"

type EVMFaucetStartArgs struct {
	Network   string `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
	Address   string `json:"address" required:"true" pattern:"^0x[0-9a-fA-F]{40}$" description:"0x-prefixed address to fund"`
	AmountWei string `json:"amount_wei,omitempty" pattern:"^[0-9]*[1-9][0-9]*$" description:"Exact payout as decimal wei; defaults to the faucet minimum"`
	RequestID string `json:"request_id,omitempty" pattern:"(?s).+" description:"Recovery key for this claim (1–128 bytes). Reuse it to recover the same job."`
}

type EVMFaucetStatusArgs struct {
	JobID string `json:"job_id" required:"true" description:"Job id from evm.faucet_start"`
}

// FaucetJob is a faucet claim the server runs in the background. State moves
// from mining to submitted to confirmed, or to failed; Terminal means the
// background work has stopped, whatever the state.
type FaucetJob struct {
	ID          string    `json:"job_id"`
	Network     string    `json:"network"`
	Address     string    `json:"address"`
	AmountWei   string    `json:"amount_wei,omitempty"`
	State       string    `json:"state"`
	Session     string    `json:"session,omitempty"`
	ClaimHash   string    `json:"claim_hash,omitempty"`
	BlockNumber uint64    `json:"block_number,omitempty"`
	Error       string    `json:"error,omitempty"`
	Terminal    bool      `json:"terminal"`
	StartedAt   time.Time `json:"started_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

const (
	FaucetJobMining    = "mining"
	FaucetJobSubmitted = "submitted"
	FaucetJobConfirmed = "confirmed"
	FaucetJobFailed    = "failed"
)
