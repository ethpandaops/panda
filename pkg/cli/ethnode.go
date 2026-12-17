package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var ethnodeCmd = &cobra.Command{
	GroupID: groupDirect,
	Use:     "ethnode",
	Short:   "Query Ethereum beacon and execution nodes",
	Long: `Direct access to Ethereum beacon and execution node APIs.
Nodes are identified by network id and instance name. Use 'panda ethnode
networks' to discover network ids before calling a node endpoint. Instance
names come from the network's node inventory or observability data; direct node
access does not enumerate every instance. Use instance "lb" for the
load-balanced endpoint.

Examples:
  panda ethnode list-datasources
  panda ethnode networks
  panda ethnode syncing <network-id> <instance>
  panda ethnode peers <network-id> <instance>
  panda ethnode finality <network-id> <instance>
  panda ethnode block <network-id> <instance> latest
  panda ethnode beacon-get <network-id> <instance> /eth/v1/node/identity`,
}

func init() {
	rootCmd.AddCommand(ethnodeCmd)

	ethNodeBlockCmd.Flags().BoolVar(&ethNodeBlockFullTx, "full-tx", false, "Include full transaction objects instead of hashes")

	ethnodeCmd.AddCommand(
		ethNodeListDatasourcesCmd,
		ethNodeNetworksCmd,
		ethNodeSyncingCmd,
		ethNodeVersionCmd,
		ethNodeHealthCmd,
		ethNodePeersCmd,
		ethNodePeerListCmd,
		ethNodeFinalityCmd,
		ethNodeHeaderCmd,
		ethNodeConfigSpecCmd,
		ethNodeForkScheduleCmd,
		ethNodeDepositContractCmd,
		ethNodeBlockNumberCmd,
		ethNodeBlockCmd,
		ethNodeChainIDCmd,
		ethNodeExecSyncingCmd,
		ethNodeExecPeersCmd,
		ethNodeBeaconGetCmd,
		ethNodeExecRPCCmd,
	)

	for _, cmd := range []*cobra.Command{
		ethNodeSyncingCmd, ethNodeVersionCmd, ethNodeHealthCmd, ethNodePeersCmd, ethNodePeerListCmd,
		ethNodeFinalityCmd, ethNodeHeaderCmd, ethNodeConfigSpecCmd, ethNodeForkScheduleCmd, ethNodeDepositContractCmd,
		ethNodeBlockNumberCmd, ethNodeBlockCmd, ethNodeChainIDCmd, ethNodeExecSyncingCmd, ethNodeExecPeersCmd,
		ethNodeBeaconGetCmd, ethNodeExecRPCCmd,
	} {
		cmd.ValidArgsFunction = completeEthNodeArgs
	}

	covers(ethNodeVersionCmd, operations.EthNodeGetNodeVersion.Definition, operations.EthNodeWeb3ClientVersion.Definition)

	Skip(operations.EthNodeBeaconPost, "it relays any write to a beacon node for the person operating the server; "+
		"run it with panda trigger ethnode.beacon_post so a write never looks like one of the read commands")
}

func nodeArgs(args []string) (operations.EthNodeArgs, error) {
	return operations.EthNodeArgs{Network: args[0], Instance: args[1]}, nil
}

var ethNodeListDatasourcesCmd = &cobra.Command{
	Use:   "list-datasources",
	Short: "List available ethnode datasources",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		response, err := runServerOperation(cmd, "ethnode.list_datasources", map[string]any{})
		if err != nil {
			return err
		}

		return printDatasourceList(response)
	},
}

var ethNodeNetworksCmd = adapt(&cobra.Command{
	Use:   "networks",
	Short: "List active networks reachable for direct node access",
	Args:  cobra.NoArgs,
}, operations.EthNodeListNetworks, func([]string) (operations.EthNodeListNetworksArgs, error) {
	return operations.EthNodeListNetworksArgs{}, nil
}, func(list operations.EthNodeNetworks) error {
	if len(list.Networks) == 0 {
		fmt.Println("No ethnode-reachable active networks found.")

		return nil
	}

	for _, network := range list.Networks {
		fmt.Println(network.Name)
	}

	return nil
})

var ethNodeSyncingCmd = adapt(&cobra.Command{
	Use:   "syncing <network> <instance>",
	Short: "Get beacon node sync status",
	Args:  cobra.ExactArgs(2),
}, operations.EthNodeGetNodeSyncing, nodeArgs, func(syncing operations.BeaconNodeSyncing) error {
	status := syncing.Data
	printKeyValue([][2]string{
		{"Head slot", status.HeadSlot},
		{"Sync distance", status.SyncDistance},
		{"Is syncing", strconv.FormatBool(status.IsSyncing)},
		{"Is optimistic", optionalBool(status.IsOptimistic)},
		{"EL offline", optionalBool(status.ELOffline)},
	})

	return nil
})

func optionalBool(value *bool) string {
	if value == nil {
		return "not reported"
	}

	return strconv.FormatBool(*value)
}

var ethNodeVersionCmd = &cobra.Command{
	Use:   "version <network> <instance>",
	Short: "Get node software version",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		node, _ := nodeArgs(args)

		beacon, err := call(commandContext(cmd), operations.EthNodeGetNodeVersion, node)
		if err != nil {
			return err
		}

		execution, execErr := call(commandContext(cmd), operations.EthNodeWeb3ClientVersion, node)

		if isJSON() {
			if execErr != nil {
				return printJSON(map[string]any{"beacon": beacon.value, "execution_error": execErr.Error()})
			}

			return printJSON(map[string]any{"beacon": beacon.value, "execution": execution.value})
		}

		fmt.Printf("CL: %s\n", beacon.value.Data.Version)

		if execErr != nil {
			_, _ = fmt.Fprintf(os.Stderr, "EL: (error: %v)\n", execErr)

			return nil
		}

		fmt.Printf("EL: %s\n", execution.value.Version)

		return nil
	},
}

var ethNodeHealthCmd = adapt(&cobra.Command{
	Use:   "health <network> <instance>",
	Short: "Get beacon node health status",
	Args:  cobra.ExactArgs(2),
}, operations.EthNodeGetNodeHealth, nodeArgs, func(health operations.BeaconNodeHealth) error {
	switch health.StatusCode {
	case 200:
		fmt.Println("Healthy (200)")
	case 206:
		fmt.Println("Syncing (206)")
	case 503:
		fmt.Println("Not initialized (503)")
	default:
		fmt.Printf("Status: %d\n", health.StatusCode)
	}

	return nil
})

var ethNodePeersCmd = adapt(&cobra.Command{
	Use:   "peers <network> <instance>",
	Short: "Get beacon node peer counts",
	Args:  cobra.ExactArgs(2),
}, operations.EthNodeGetPeerCount, nodeArgs, func(count operations.BeaconPeerCount) error {
	counts := count.Data

	var total uint64

	for _, value := range []string{counts.Connected, counts.Disconnected, counts.Connecting, counts.Disconnecting} {
		n, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return fmt.Errorf("the beacon node sent a peer count of %q: %w", value, err)
		}

		total += n
	}

	printKeyValue([][2]string{
		{"Connected", counts.Connected},
		{"Disconnected", counts.Disconnected},
		{"Connecting", counts.Connecting},
		{"Disconnecting", counts.Disconnecting},
		{"Total", strconv.FormatUint(total, 10)},
	})

	return nil
})

var ethNodePeerListCmd = adapt(&cobra.Command{
	Use:   "peer-list <network> <instance>",
	Short: "List beacon node peers with state, direction and address",
	Args:  cobra.ExactArgs(2),
}, operations.EthNodeGetPeers, nodeArgs, func(peers operations.BeaconPeers) error {
	rows := make([][]string, 0, len(peers.Data))
	for _, peer := range peers.Data {
		rows = append(rows, []string{peer.PeerID, peer.State, peer.Direction, peer.LastSeenP2PAddress})
	}

	printTable([]string{"PEER ID", "STATE", "DIRECTION", "LAST SEEN ADDRESS"}, rows)

	return nil
})

var ethNodeFinalityCmd = adapt(&cobra.Command{
	Use:   "finality <network> <instance> [state-id]",
	Short: "Get finality checkpoints",
	Args:  cobra.RangeArgs(2, 3),
}, operations.EthNodeGetFinalityCheckpoints, func(args []string) (operations.EthNodeFinalityArgs, error) {
	finality := operations.EthNodeFinalityArgs{Network: args[0], Instance: args[1]}
	if len(args) == 3 {
		finality.StateID = args[2]
	}

	return finality, nil
}, func(checkpoints operations.BeaconFinalityCheckpoints) error {
	checkpoint := func(c operations.BeaconCheckpoint) string {
		return fmt.Sprintf("epoch %s (root: %s)", c.Epoch, c.Root)
	}

	printKeyValue([][2]string{
		{"Finalized", checkpoint(checkpoints.Data.Finalized)},
		{"Current justified", checkpoint(checkpoints.Data.CurrentJustified)},
		{"Previous justified", checkpoint(checkpoints.Data.PreviousJustified)},
	})

	return nil
})

var ethNodeHeaderCmd = adapt(&cobra.Command{
	Use:   "header <network> <instance> [slot]",
	Short: "Get beacon block header",
	Args:  cobra.RangeArgs(2, 3),
}, operations.EthNodeGetBeaconHeaders, func(args []string) (operations.EthNodeHeaderArgs, error) {
	header := operations.EthNodeHeaderArgs{Network: args[0], Instance: args[1]}
	if len(args) == 3 {
		header.Slot = args[2]
	}

	return header, nil
}, func(header operations.BeaconBlockHeader) error {
	message := header.Data.Header.Message
	printKeyValue([][2]string{
		{"Slot", message.Slot},
		{"Proposer index", message.ProposerIndex},
		{"Root", header.Data.Root},
		{"Parent root", message.ParentRoot},
	})

	return nil
})

var ethNodeConfigSpecCmd = adapt(&cobra.Command{
	Use:   "config-spec <network> <instance>",
	Short: "Get the chain config and preset values a beacon node runs with",
	Args:  cobra.ExactArgs(2),
}, operations.EthNodeGetConfigSpec, nodeArgs, func(spec operations.BeaconConfigSpec) error {
	pairs := make([][2]string, 0, len(spec.Data))
	for _, name := range slices.Sorted(maps.Keys(spec.Data)) {
		var text string
		if json.Unmarshal(spec.Data[name], &text) != nil {
			text = string(spec.Data[name])
		}

		pairs = append(pairs, [2]string{name, text})
	}

	printKeyValue(pairs)

	return nil
})

var ethNodeForkScheduleCmd = adapt(&cobra.Command{
	Use:   "fork-schedule <network> <instance>",
	Short: "Get a beacon node's fork versions and activation epochs",
	Args:  cobra.ExactArgs(2),
}, operations.EthNodeGetForkSchedule, nodeArgs, func(schedule operations.BeaconForkSchedule) error {
	rows := make([][]string, 0, len(schedule.Data))
	for _, fork := range schedule.Data {
		rows = append(rows, []string{fork.Epoch, fork.CurrentVersion, fork.PreviousVersion})
	}

	printTable([]string{"EPOCH", "CURRENT VERSION", "PREVIOUS VERSION"}, rows)

	return nil
})

var ethNodeDepositContractCmd = adapt(&cobra.Command{
	Use:   "deposit-contract <network> <instance>",
	Short: "Get the deposit contract address and chain id a beacon node uses",
	Args:  cobra.ExactArgs(2),
}, operations.EthNodeGetDepositContract, nodeArgs, func(contract operations.BeaconDepositContract) error {
	printKeyValue([][2]string{
		{"Address", contract.Data.Address},
		{"Chain id", contract.Data.ChainID},
	})

	return nil
})

var ethNodeBlockNumberCmd = adapt(&cobra.Command{
	Use:   "block-number <network> <instance>",
	Short: "Get latest execution layer block number",
	Args:  cobra.ExactArgs(2),
}, operations.EthNodeEthBlockNumber, nodeArgs, func(number operations.EthBlockNumber) error {
	fmt.Println(number.BlockNumber)

	return nil
})

var ethNodeBlockFullTx bool

var ethNodeBlockCmd = adapt(&cobra.Command{
	Use:   "block <network> <instance> [block]",
	Short: "Get an execution block by 0x hex number or tag (latest, safe, finalized, ...)",
	Args:  cobra.RangeArgs(2, 3),
}, operations.EthNodeEthGetBlockByNumber, func(args []string) (operations.EthNodeBlockArgs, error) {
	block := operations.EthNodeBlockArgs{Network: args[0], Instance: args[1], FullTx: ethNodeBlockFullTx}
	if len(args) == 3 {
		block.Block = args[2]
	}

	return block, nil
}, func(block operations.ExecutionBlock) error {
	pairs := [][2]string{
		{"Number", quantity(block.Number)},
		{"Hash", block.Hash},
		{"Parent hash", block.ParentHash},
		{"Timestamp", quantity(block.Timestamp)},
		{"Gas used", quantity(block.GasUsed)},
		{"Gas limit", quantity(block.GasLimit)},
	}

	if block.BaseFeePerGas != nil {
		pairs = append(pairs, [2]string{"Base fee (wei)", quantity(*block.BaseFeePerGas)})
	}

	printKeyValue(append(pairs, [2]string{"Transactions", strconv.Itoa(len(block.Transactions))}))

	return nil
})

func quantity(hex string) string {
	value, err := strconv.ParseUint(strings.TrimPrefix(hex, "0x"), 16, 64)
	if err != nil {
		return hex
	}

	return strconv.FormatUint(value, 10)
}

var ethNodeChainIDCmd = adapt(&cobra.Command{
	Use:   "chain-id <network> <instance>",
	Short: "Get an execution node's chain id",
	Args:  cobra.ExactArgs(2),
}, operations.EthNodeEthChainID, nodeArgs, func(id operations.EthChainID) error {
	fmt.Println(id.ChainID)

	return nil
})

var ethNodeExecSyncingCmd = adapt(&cobra.Command{
	Use:   "exec-syncing <network> <instance>",
	Short: "Get an execution node's sync status",
	Args:  cobra.ExactArgs(2),
}, operations.EthNodeEthSyncing, nodeArgs, func(syncing operations.EthSyncing) error {
	if !syncing.Syncing {
		fmt.Println("Not syncing")

		return nil
	}

	printKeyValue([][2]string{
		{"Starting block", quantity(syncing.StartingBlock)},
		{"Current block", quantity(syncing.CurrentBlock)},
		{"Highest block", quantity(syncing.HighestBlock)},
	})

	return nil
})

var ethNodeExecPeersCmd = adapt(&cobra.Command{
	Use:   "exec-peers <network> <instance>",
	Short: "Get an execution node's peer count",
	Args:  cobra.ExactArgs(2),
}, operations.EthNodeNetPeerCount, nodeArgs, func(count operations.NetPeerCount) error {
	fmt.Println(count.PeerCount)

	return nil
})

var ethNodeBeaconGetCmd = adapt(&cobra.Command{
	Use:   "beacon-get <network> <instance> <path>",
	Short: "GET any beacon API endpoint (always JSON)",
	Long: `Make a GET request to any beacon API endpoint.
The path should start with / (e.g., /eth/v1/node/identity).

Examples:
  panda ethnode beacon-get <network-id> <instance> /eth/v1/node/identity
  panda ethnode beacon-get <network-id> <instance> /eth/v1/config/deposit_contract`,
	Args: cobra.ExactArgs(3),
}, operations.EthNodeBeaconGet, func(args []string) (operations.EthNodeBeaconGetArgs, error) {
	return operations.EthNodeBeaconGetArgs{Network: args[0], Instance: args[1], Path: args[2]}, nil
}, func(media operations.Media) error {
	data, err := io.ReadAll(media.Body)
	if err != nil {
		return err
	}

	return printJSONBytes(data)
})

var ethNodeExecRPCCmd = adapt(&cobra.Command{
	Use:   "exec-rpc <network> <instance> <method> [params-json]",
	Short: "Call a read-only JSON-RPC method on an execution node",
	Long: `Make a read-only JSON-RPC call to an execution node, such as eth_call,
eth_getLogs or debug_traceTransaction. Methods that change node state, such as
eth_sendRawTransaction, are refused.
Params should be a JSON array string.

Examples:
  panda ethnode exec-rpc <network-id> <instance> eth_blockNumber
  panda ethnode exec-rpc <network-id> <instance> eth_getBlockByNumber '["latest", false]'
  panda ethnode exec-rpc <network-id> <instance> eth_chainId`,
	Args: cobra.RangeArgs(3, 4),
}, operations.EthNodeExecutionRPC, func(args []string) (operations.EthNodeExecutionRPCArgs, error) {
	rpc := operations.EthNodeExecutionRPCArgs{Network: args[0], Instance: args[1], Method: args[2]}

	if len(args) == 4 {
		decoder := json.NewDecoder(strings.NewReader(args[3]))
		decoder.UseNumber()

		if err := decoder.Decode(&rpc.Params); err != nil {
			return rpc, fmt.Errorf("invalid params JSON (must be an array): %w", err)
		}
	}

	return rpc, nil
}, func(media operations.Media) error {
	data, err := io.ReadAll(media.Body)
	if err != nil {
		return err
	}

	if isJSON() {
		return printJSONBytes(data)
	}

	var answer struct {
		Result json.RawMessage `json:"result"`
	}

	if json.Unmarshal(data, &answer) != nil || len(answer.Result) == 0 {
		return printJSONBytes(data)
	}

	var text string
	if json.Unmarshal(answer.Result, &text) == nil {
		fmt.Println(text)

		return nil
	}

	return printJSONBytes(bytes.TrimSpace(answer.Result))
})
