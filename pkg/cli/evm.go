package cli

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

func init() {
	evm := operationGroupCmd("evm")
	evm.AddCommand(newEVMWalletCommand())
	var amount, requestID string
	var noWait bool
	var waitTimeout time.Duration
	claim := &cobra.Command{
		Use: "faucet <network> <address>", Short: "Start or recover a claim; wait for a successful receipt",
		Long: `Fund a previously saved wallet through a bounded server-owned job.
Discover network IDs with 'panda ethnode list-networks'. The faucet needs the
address only. Save the wallet before funding. Interrupting this CLI wait
does not cancel the job; recover with
'panda evm faucet-status <job-id> --wait'.
Repeating the same network/address/amount recovers the existing claim for
one hour after completion. Use a new --request-id only for an intentional
additional claim after checking the original address balance and receipt.
Jobs do not survive a local server restart. --no-wait returns immediately.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !noWait && waitTimeout <= 0 {
				return fmt.Errorf("--wait-timeout must be positive")
			}
			start := operations.EVMFaucetStartArgs{Network: args[0], Address: args[1], AmountWei: amount, RequestID: requestID}
			var job operations.FaucetJob
			if err := callOperation(commandContext(cmd), operations.EVMFaucetStart.ID, start, &job); err != nil {
				return err
			}
			if noWait {
				return printJSON(job)
			}
			id := job.ID
			if id == "" {
				return fmt.Errorf("faucet returned no job_id")
			}
			fmt.Fprintf(os.Stderr, "Faucet job: %s; recover with panda evm faucet-status %s --wait\n", id, id)
			return waitFaucetJob(commandContext(cmd), id, waitTimeout)
		},
	}
	claim.Flags().StringVar(&amount, "amount-wei", "", "Exact payout as decimal wei (default: faucet minimum)")
	claim.Flags().StringVar(&requestID, "request-id", "", "Stable recovery key; a new key intentionally starts an additional claim")
	claim.Flags().BoolVar(&noWait, "no-wait", false, "Return the job immediately; poll with faucet-status")
	claim.Flags().DurationVar(&waitTimeout, "wait-timeout", 13*time.Minute, "CLI wait budget; timeout leaves the server job running")
	claim.ValidArgsFunction = completeArg(operations.EthNodeGetNodeSyncing.Definition, operations.EthNodeGetNodeSyncing.Args[0])
	evm.AddCommand(claim)
}

func addFaucetWait(status *cobra.Command) {
	var (
		wait    bool
		timeout time.Duration
	)

	status.Flags().BoolVar(&wait, "wait", false, "Wait for a successful on-chain receipt")
	status.Flags().DurationVar(&timeout, "wait-timeout", 13*time.Minute, "CLI wait budget; timeout leaves the server job running")

	read := status.RunE
	status.RunE = func(cmd *cobra.Command, args []string) error {
		if wait {
			return waitFaucetJob(commandContext(cmd), args[0], timeout)
		}

		return read(cmd, args)
	}
}

func waitFaucetJob(parent context.Context, id string, timeout time.Duration) error {
	if timeout <= 0 {
		return fmt.Errorf("wait timeout must be positive; job %s remains recoverable", id)
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	for {
		var job operations.FaucetJob
		if err := callOperation(ctx, operations.EVMFaucetStatus.ID, operations.EVMFaucetStatusArgs{JobID: id}, &job); err != nil {
			return fmt.Errorf("faucet wait failed; recover job %s with faucet-status: %w", id, err)
		}
		switch {
		case job.State == operations.FaucetJobConfirmed:
			return printJSON(job)
		case job.State == operations.FaucetJobFailed || job.Terminal:
			if err := printJSON(job); err != nil {
				return err
			}
			return fmt.Errorf("job %s ended without confirmation: %s; check the original balance/receipt before retrying", id, job.Error)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("faucet wait ended; recover job %s with faucet-status: %w", id, ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
}
