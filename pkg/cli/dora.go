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
  panda dora slot hoodi 1000000
  panda dora epoch hoodi 100`,
}

func init() {
	rootCmd.AddCommand(doraCmd)

	doraCmd.AddCommand(
		doraNetworksCmd,
		doraOverviewCmd,
		doraValidatorCmd,
		doraSlotCmd,
		doraEpochCmd,
	)

	doraOverviewCmd.ValidArgsFunction = completeNetworkNames
	doraValidatorCmd.ValidArgsFunction = completeNetworkNames
	doraSlotCmd.ValidArgsFunction = completeNetworkNames
	doraEpochCmd.ValidArgsFunction = completeNetworkNames
}

var doraNetworksCmd = &cobra.Command{
	Use:   "networks",
	Short: "List networks with Dora explorers",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		response, err := runServerOperation(cmd, "dora.list_networks", map[string]any{})
		if err != nil {
			return err
		}

		return printListing(response, "networks", "No networks with Dora explorers found.")
	},
}

var doraOverviewCmd = &cobra.Command{
	Use:   "overview <network>",
	Short: "Get network overview",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		response, err := runServerOperation(cmd, "dora.get_network_overview", map[string]any{
			"network": args[0],
		})
		if err != nil {
			return err
		}

		if isJSON() {
			return printJSON(response)
		}

		data, _ := response.Data.(map[string]any)

		pairs := [][2]string{
			{"Network", args[0]},
			{"Current epoch", fmt.Sprintf("%v", data["current_epoch"])},
		}

		for _, kv := range [][2]string{
			{"Current slot", "current_slot"},
			{"Current epoch start slot", "current_epoch_start_slot"},
			{"Finalized epoch", "finalized_epoch"},
			{"Finalized epoch start slot", "finalized_epoch_start_slot"},
			{"Epochs since finality", "epochs_since_finality"},
			{"Finalizing", "finalizing"},
			{"Synced", "is_synced"},
		} {
			if value, ok := data[kv[1]]; ok {
				pairs = append(pairs, [2]string{kv[0], fmt.Sprintf("%v", value)})
			}
		}

		if participation, ok := data["participation"].(map[string]any); ok {
			if rate, ok := participation["rate"].(float64); ok {
				pairs = append(pairs, [2]string{"Participation rate", fmt.Sprintf("%.2f%%", rate)})
			}
		}

		for _, kv := range [][2]string{
			{"Active validators", "active_validator_count"},
			{"Total validators", "total_validator_count"},
			{"Pending validators", "pending_validator_count"},
			{"Exited validators", "exited_validator_count"},
		} {
			if value, ok := data[kv[1]]; ok {
				pairs = append(pairs, [2]string{kv[0], fmt.Sprintf("%v", value)})
			}
		}
		if warnings, ok := data["data_quality_warnings"]; ok {
			pairs = append(pairs, [2]string{"Data warning", formatDoraWarnings(warnings)})
		}

		printKeyValue(pairs)

		return nil
	},
}

func formatDoraWarnings(value any) string {
	warnings, ok := value.([]any)
	if !ok {
		return fmt.Sprintf("%v", value)
	}

	parts := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		parts = append(parts, fmt.Sprintf("%v", warning))
	}

	return strings.Join(parts, "; ")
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

var doraSlotCmd = &cobra.Command{
	Use:   "slot <network> <slot-or-hash>",
	Short: "Get slot details (always JSON)",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		response, err := runServerOperationRaw(cmd, "dora.get_slot", map[string]any{
			"network":      args[0],
			"slot_or_hash": args[1],
		})
		if err != nil {
			return err
		}

		return printJSONBytes(response.Body)
	},
}

var doraEpochCmd = &cobra.Command{
	Use:   "epoch <network> <epoch>",
	Short: "Get epoch summary (always JSON)",
	Long: `Get the Dora summary for a single epoch (always JSON).

The summary fields are nested under the top-level "data" key and use lowercase
names (e.g. data.finalized, data.globalparticipationrate, data.attestationscount).

Query a COMPLETED epoch. A future epoch returns no data, and the head
(in-progress) epoch reports partial, artificially low participation because it
is still being filled (and can be null right at the epoch boundary). For a
reliable snapshot use head_epoch - 1.

Examples:
  panda dora epoch hoodi 100`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		response, err := runServerOperationRaw(cmd, "dora.get_epoch", map[string]any{
			"network": args[0],
			"epoch":   args[1],
		})
		if err != nil {
			return err
		}

		return printJSONBytes(response.Body)
	},
}
