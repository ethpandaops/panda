package cli

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var doraCmd = &cobra.Command{
	GroupID: groupDirect,
	Use:     "dora",
	Short:   "Query Dora beacon chain explorer",
	Long: `Query the Dora beacon chain explorer for network status, validators, and slots.

Examples:
  panda dora networks
  panda dora overview hoodi
  panda dora validator hoodi 12345
  panda dora validators hoodi --status active_exiting
  panda dora slot hoodi 1000000
  panda dora epoch hoodi 100
  panda dora link slot hoodi 1000000`,
}

func init() {
	rootCmd.AddCommand(doraCmd)

	doraCmd.AddCommand(
		doraNetworksCmd,
		doraOverviewCmd,
		doraValidatorCmd,
		doraValidatorsCmd,
		doraSlotCmd,
		doraEpochCmd,
		doraLinkCmd,
	)

	doraLinkCmd.AddCommand(
		doraLinkValidatorCmd,
		doraLinkSlotCmd,
		doraLinkEpochCmd,
		doraLinkAddressCmd,
		doraLinkBlockCmd,
	)

	for _, cmd := range []*cobra.Command{
		doraOverviewCmd, doraValidatorCmd, doraValidatorsCmd, doraSlotCmd, doraEpochCmd,
		doraLinkValidatorCmd, doraLinkSlotCmd, doraLinkEpochCmd, doraLinkAddressCmd, doraLinkBlockCmd,
	} {
		cmd.ValidArgsFunction = completeNetworkNames
	}

	doraValidatorsCmd.Flags().Uint64Var(&doraValidatorsArgs.Limit, "limit", 0, "Maximum validators; defaults to 100, Dora caps it at 1000")
	doraValidatorsCmd.Flags().StringVar(&doraValidatorsArgs.Status, "status", "", "Comma-separated statuses, e.g. active_ongoing,exited_slashed")
}

var doraNetworksCmd = serviceNetworksCmd("List networks with Dora explorers", operations.DoraListNetworks, "No networks with Dora explorers found.")

var doraOverviewCmd = adapt(&cobra.Command{
	Use:   "overview <network>",
	Short: "Get network overview",
	Args:  cobra.ExactArgs(1),
}, operations.DoraGetNetworkOverview, func(args []string) (operations.ServiceNetworkArgs, error) {
	return operations.ServiceNetworkArgs{Network: args[0]}, nil
}, printDoraOverview)

func printDoraOverview(o operations.DoraNetworkOverview) error {
	var pairs [][2]string

	if o.NetworkInfo != nil {
		pairs = append(pairs, [2]string{"Network", o.NetworkInfo.NetworkName})
	}

	pairs = append(pairs, [][2]string{
		{"Current epoch", strconv.FormatUint(o.CurrentEpoch, 10)},
		{"Current slot", strconv.FormatUint(o.CurrentSlot, 10)},
		{"Current epoch start slot", strconv.FormatUint(o.CurrentEpochStartSlot, 10)},
		{"Finalized epoch", strconv.FormatUint(o.FinalizedEpoch, 10)},
		{"Finalized epoch start slot", strconv.FormatUint(o.FinalizedEpochStartSlot, 10)},
		{"Epochs since finality", strconv.FormatUint(o.EpochsSinceFinality, 10)},
		{"Finalizing", strconv.FormatBool(o.Finalizing)},
		{"Synced", strconv.FormatBool(o.IsSynced)},
	}...)

	if o.Participation != nil && o.Participation.Rate != nil {
		pairs = append(pairs, [2]string{"Participation rate", fmt.Sprintf("%.2f%%", *o.Participation.Rate)})
	}

	pairs = append(pairs, [][2]string{
		{"Active validators", strconv.FormatUint(o.ActiveValidatorCount, 10)},
		{"Total validators", strconv.FormatUint(o.TotalValidatorCount, 10)},
		{"Pending validators", strconv.FormatUint(o.PendingValidatorCount, 10)},
		{"Exited validators", strconv.FormatUint(o.ExitedValidatorCount, 10)},
	}...)

	if len(o.DataQualityWarnings) > 0 {
		pairs = append(pairs, [2]string{"Data warning", printable(strings.Join(o.DataQualityWarnings, "; "))})
	}

	printKeyValue(pairs)

	return nil
}

var doraValidatorCmd = adapt(&cobra.Command{
	Use:   "validator <network> <index-or-pubkey>",
	Short: "Get a validator's status, balances and epochs",
	Args:  cobra.ExactArgs(2),
}, operations.DoraGetValidator, func(args []string) (operations.DoraGetValidatorArgs, error) {
	return operations.DoraGetValidatorArgs{Network: args[0], IndexOrPubkey: args[1]}, nil
}, printDoraValidator)

func printDoraValidator(v operations.DoraValidator) error {
	pairs := [][2]string{
		{"Index", strconv.FormatUint(v.Index, 10)},
		{"Pubkey", v.Pubkey},
	}

	if v.Name != "" {
		pairs = append(pairs, [2]string{"Name", printable(v.Name)})
	}

	printKeyValue(append(pairs, [][2]string{
		{"Status", v.Status},
		{"Online", strconv.FormatBool(v.Online)},
		{"Slashed", strconv.FormatBool(v.Slashed)},
		{"Balance", formatGwei(v.Balance)},
		{"Effective balance", formatGwei(v.EffectiveBalance)},
		{"Activation eligibility epoch", formatEpoch(v.ActivationEligibilityEpoch)},
		{"Activation epoch", formatEpoch(v.ActivationEpoch)},
		{"Exit epoch", formatEpoch(v.ExitEpoch)},
		{"Withdrawable epoch", formatEpoch(v.WithdrawableEpoch)},
		{"Withdrawal credentials", v.WithdrawalCredentials},
	}...))

	return nil
}

func formatGwei(gwei uint64) string {
	whole, fraction := gwei/1e9, strings.TrimRight(fmt.Sprintf("%09d", gwei%1e9), "0")
	if fraction == "" {
		return fmt.Sprintf("%d ETH", whole)
	}

	return fmt.Sprintf("%d.%s ETH", whole, fraction)
}

func formatEpoch(epoch uint64) string {
	if epoch == math.MaxUint64 {
		return "not set"
	}

	return strconv.FormatUint(epoch, 10)
}

var doraValidatorsArgs operations.DoraGetValidatorsArgs

var doraValidatorsCmd = adapt(&cobra.Command{
	Use:   "validators <network>",
	Short: "List the first page of validators with status and balances",
	Args:  cobra.ExactArgs(1),
}, operations.DoraGetValidators, func(args []string) (operations.DoraGetValidatorsArgs, error) {
	a := doraValidatorsArgs
	a.Network = args[0]

	return a, nil
}, printDoraValidators)

func printDoraValidators(page operations.DoraValidators) error {
	if len(page.Validators) == 0 {
		fmt.Println("No validators found.")

		return nil
	}

	rows := make([][]string, 0, len(page.Validators))
	for _, v := range page.Validators {
		rows = append(rows, []string{
			strconv.FormatUint(v.Index, 10),
			v.Status,
			formatGwei(v.Balance),
			formatGwei(v.EffectiveBalance),
			strconv.FormatBool(v.Slashed),
			printable(v.Name),
		})
	}

	printTable([]string{"INDEX", "STATUS", "BALANCE", "EFFECTIVE BALANCE", "SLASHED", "NAME"}, rows)
	fmt.Printf("%d of %d validators\n", page.Count, page.TotalCount)

	return nil
}

var doraSlotCmd = adapt(&cobra.Command{
	Use:   "slot <network> <slot-or-hash>",
	Short: "Get slot details (always JSON)",
	Args:  cobra.ExactArgs(2),
}, operations.DoraGetSlot, func(args []string) (operations.DoraSlotArgs, error) {
	return operations.DoraSlotArgs{Network: args[0], SlotOrHash: args[1]}, nil
}, printValueJSON[operations.DoraSlot])

var doraEpochCmd = adapt(&cobra.Command{
	Use:   "epoch <network> <epoch>",
	Short: "Get epoch summary (always JSON)",
	Long: `Get the Dora summary for a single epoch (always JSON).

The summary fields use Dora's lowercase names (e.g. finalized,
globalparticipationrate, attestationscount).

Query a COMPLETED epoch. A future epoch is refused, and the head
(in-progress) epoch reports partial, artificially low participation because it
is still being filled. For a reliable snapshot use head_epoch - 1. The epoch
can also be latest or finalized.

Examples:
  panda dora epoch hoodi 100`,
	Args: cobra.ExactArgs(2),
}, operations.DoraGetEpoch, func(args []string) (operations.DoraGetEpochArgs, error) {
	return operations.DoraGetEpochArgs{Network: args[0], Epoch: args[1]}, nil
}, printValueJSON[operations.DoraEpoch])

var doraLinkCmd = &cobra.Command{
	Use:   "link",
	Short: "Print Dora explorer URLs for validators, slots, epochs, addresses and blocks",
}

var doraLinkValidatorCmd = adapt(&cobra.Command{
	Use:   "validator <network> <index-or-pubkey>",
	Short: "Print the Dora URL of a validator",
	Args:  cobra.ExactArgs(2),
}, operations.DoraLinkValidator, func(args []string) (operations.DoraGetValidatorArgs, error) {
	return operations.DoraGetValidatorArgs{Network: args[0], IndexOrPubkey: args[1]}, nil
}, printLink)

var doraLinkSlotCmd = adapt(&cobra.Command{
	Use:   "slot <network> <slot-or-root>",
	Short: "Print the Dora URL of a slot or beacon block root",
	Args:  cobra.ExactArgs(2),
}, operations.DoraLinkSlot, func(args []string) (operations.DoraSlotArgs, error) {
	return operations.DoraSlotArgs{Network: args[0], SlotOrHash: args[1]}, nil
}, printLink)

var doraLinkEpochCmd = adapt(&cobra.Command{
	Use:   "epoch <network> <epoch>",
	Short: "Print the Dora URL of an epoch",
	Args:  cobra.ExactArgs(2),
}, operations.DoraLinkEpoch, func(args []string) (operations.DoraLinkEpochArgs, error) {
	return operations.DoraLinkEpochArgs{Network: args[0], Epoch: args[1]}, nil
}, printLink)

var doraLinkAddressCmd = adapt(&cobra.Command{
	Use:   "address <network> <address>",
	Short: "Print the Dora URL of an execution address",
	Args:  cobra.ExactArgs(2),
}, operations.DoraLinkAddress, func(args []string) (operations.DoraLinkAddressArgs, error) {
	return operations.DoraLinkAddressArgs{Network: args[0], Address: args[1]}, nil
}, printLink)

var doraLinkBlockCmd = adapt(&cobra.Command{
	Use:   "block <network> <number-or-hash>",
	Short: "Print the Dora URL of an execution block",
	Args:  cobra.ExactArgs(2),
}, operations.DoraLinkBlock, func(args []string) (operations.DoraLinkBlockArgs, error) {
	return operations.DoraLinkBlockArgs{Network: args[0], NumberOrHash: args[1]}, nil
}, printLink)
