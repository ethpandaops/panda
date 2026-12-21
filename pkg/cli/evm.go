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
	evm := &cobra.Command{GroupID: groupDirect, Use: "evm", Short: "Fund saved wallets with recoverable faucet jobs"}
	rootCmd.AddCommand(evm)
	evm.AddCommand(newEVMWalletCommand())
	var amount, requestID string
	var noWait bool
	var waitTimeout time.Duration
	claim := &cobra.Command{
		Use: "faucet <network> <address>", Short: "Start or recover a claim; wait for a successful receipt",
		Long: `Fund a previously saved wallet through a bounded server-owned job.
Discover network IDs with 'panda ethnode networks'. The faucet needs the
address only. Save the wallet before funding. Interrupting this CLI wait
does not cancel the job; recover with 'panda evm faucet-status <job-id>'.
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
			job, err := call(commandContext(cmd), operations.EVMFaucetStart, start)
			if err != nil {
				return err
			}
			if noWait {
				return present(job, printFaucetJob)
			}
			id := job.value.ID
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
	claim.ValidArgsFunction = completeEthNodeArgs
	evm.AddCommand(claim)
	var wait bool
	var statusWaitTimeout time.Duration
	status := &cobra.Command{
		Use: "faucet-status <job-id>", Short: "Read claim progress or wait for receipt confirmation", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if wait {
				return waitFaucetJob(commandContext(cmd), args[0], statusWaitTimeout)
			}
			job, err := call(commandContext(cmd), operations.EVMFaucetStatus, operations.EVMFaucetStatusArgs{JobID: args[0]})
			if err != nil {
				return err
			}
			return present(job, printFaucetJob)
		},
	}
	covers(status, operations.EVMFaucetStatus.Definition)
	covers(claim, operations.EVMFaucetStart.Definition, operations.EVMFaucetStatus.Definition)
	status.Flags().BoolVar(&wait, "wait", false, "Wait for a successful on-chain receipt")
	status.Flags().DurationVar(&statusWaitTimeout, "wait-timeout", 13*time.Minute, "CLI wait budget")
	evm.AddCommand(status)
}

func printFaucetJob(job operations.FaucetJob) error {
	return printJSON(job)
}

func waitFaucetJob(parent context.Context, id string, timeout time.Duration) error {
	if timeout <= 0 {
		return fmt.Errorf("wait timeout must be positive; job %s remains recoverable", id)
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	for {
		job, err := call(ctx, operations.EVMFaucetStatus, operations.EVMFaucetStatusArgs{JobID: id})
		if err != nil {
			return fmt.Errorf("faucet wait failed; recover job %s with faucet-status: %w", id, err)
		}
		switch {
		case job.value.State == operations.FaucetJobConfirmed:
			return present(job, printFaucetJob)
		case job.value.State == operations.FaucetJobFailed || job.value.Terminal:
			if err := present(job, printFaucetJob); err != nil {
				return err
			}
			return fmt.Errorf("job %s ended without confirmation: %s; check the original balance/receipt before retrying", id, job.value.Error)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("faucet wait ended; recover job %s with faucet-status: %w", id, ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
}
