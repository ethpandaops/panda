package commands

import (
	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/operations"
)

const ethnodeLong = `Direct access to Ethereum beacon and execution node APIs.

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
  panda ethnode beacon-get <network-id> <instance> /eth/v1/node/identity`

func ethnodeCommands() map[string][]*spec {
	networks := listNames(operations.EthNodeListNetworks.ID, "networks")
	node := func(path, short string, positional ...string) *spec {
		return run("ethnode "+path, short).args(append([]string{"network", "instance"}, positional...)...).complete("network", networks)
	}

	return map[string][]*spec{
		operations.EthNodeListNetworks.ID: {
			run("ethnode networks", "List active networks reachable for direct node access").
				template("{{if not .networks}}No ethnode-reachable active networks found.\n{{else}}{{range .networks}}{{.name}}\n{{end}}{{end}}"),
		},
		operations.EthNodeGetNodeSyncing.ID: {
			node("syncing", "Get beacon node sync status").template(`{{with .data}}Head slot:	{{.head_slot}}
Sync distance:	{{.sync_distance}}
Is syncing:	{{.is_syncing}}
Is optimistic:	{{if eq (print .is_optimistic) "true" "false"}}{{.is_optimistic}}{{else}}not reported{{end}}
EL offline:	{{if eq (print .el_offline) "true" "false"}}{{.el_offline}}{{else}}not reported{{end}}
{{end}}`),
		},
		operations.EthNodeGetNodeHealth.ID: {
			node("health", "Get beacon node health status").template(`{{if eq .status_code 200}}Healthy (200){{else if eq .status_code 206}}Syncing (206){{else if eq .status_code 503}}Not initialized (503){{else}}Status: {{.status_code}}{{end}}
`),
		},
		operations.EthNodeGetPeerCount.ID: {
			node("peers", "Get beacon node peer counts").template(`{{with .data}}Connected:	{{.connected}}
Disconnected:	{{.disconnected}}
Connecting:	{{.connecting}}
Disconnecting:	{{.disconnecting}}
Total:	{{add (add .connected .disconnected) (add .connecting .disconnecting)}}
{{end}}`),
		},
		operations.EthNodeGetPeers.ID: {
			node("peer-list", "List beacon node peers with state, direction and address").table(catalog.Table{
				Rows: "data", Columns: columns("PEER ID", "{{.peer_id}}", "STATE", "{{.state}}", "DIRECTION", `{{default "-" .direction}}`, "LAST SEEN ADDRESS", "{{.last_seen_p2p_address}}"),
			}),
		},
		operations.EthNodeGetFinalityCheckpoints.ID: {
			node("finality", "Get finality checkpoints", "state_id?").template(`{{with .data}}Finalized:	epoch {{.finalized.epoch}} (root: {{.finalized.root}})
Current justified:	epoch {{.current_justified.epoch}} (root: {{.current_justified.root}})
Previous justified:	epoch {{.previous_justified.epoch}} (root: {{.previous_justified.root}})
{{end}}`),
		},
		operations.EthNodeGetBeaconHeaders.ID: {
			node("header", "Get beacon block header", "slot?").template(`{{with .data}}Slot:	{{.header.message.slot}}
Proposer index:	{{.header.message.proposer_index}}
Root:	{{.root}}
Parent root:	{{.header.message.parent_root}}
{{end}}`),
		},
		operations.EthNodeGetConfigSpec.ID: {
			node("config-spec", "Get the chain config and preset values a beacon node runs with").template("{{range $name, $value := .data}}{{$name}}:\t{{$value}}\n{{end}}"),
		},
		operations.EthNodeGetForkSchedule.ID: {
			node("fork-schedule", "Get a beacon node's fork versions and activation epochs").table(catalog.Table{
				Rows: "data", Columns: columns("EPOCH", "{{.epoch}}", "CURRENT VERSION", "{{.current_version}}", "PREVIOUS VERSION", "{{.previous_version}}"),
			}),
		},
		operations.EthNodeGetDepositContract.ID: {
			node("deposit-contract", "Get the deposit contract address and chain id a beacon node uses").
				template("{{with .data}}Address:\t{{.address}}\nChain id:\t{{.chain_id}}\n{{end}}"),
		},
		operations.EthNodeEthBlockNumber.ID: {node("block-number", "Get latest execution layer block number").template("{{.block_number}}\n")},
		operations.EthNodeEthGetBlockByNumber.ID: {
			node("block", "Get an execution block by 0x hex number or tag (latest, safe, finalized, ...)", "block?").
				flag("full-tx", "full_tx", "Include full transaction objects instead of hashes").
				template(`Number:	{{quantity .number}}
Hash:	{{default "-" .hash}}
Parent hash:	{{.parentHash}}
Timestamp:	{{quantity .timestamp}}
Gas used:	{{quantity .gasUsed}}
Gas limit:	{{quantity .gasLimit}}
{{if .baseFeePerGas}}Base fee (wei):	{{quantity .baseFeePerGas}}
{{end}}Transactions:	{{len .transactions}}
`),
		},
		operations.EthNodeEthChainID.ID: {node("chain-id", "Get an execution node's chain id").template("{{.chain_id}}\n")},
		operations.EthNodeEthSyncing.ID: {
			node("exec-syncing", "Get an execution node's sync status").template(`{{if not .}}Not syncing
{{else}}Starting block:	{{quantity .startingBlock}}
Current block:	{{quantity .currentBlock}}
Highest block:	{{quantity .highestBlock}}
{{end}}`),
		},
		operations.EthNodeNetPeerCount.ID: {node("exec-peers", "Get an execution node's peer count").template("{{.peer_count}}\n")},
		operations.EthNodeBeaconGet.ID: {
			node("beacon-get", "GET any beacon API endpoint (always JSON)", "path").long(`
Make a GET request to any beacon API endpoint.
The path should start with / (e.g., /eth/v1/node/identity).

Examples:
  panda ethnode beacon-get <network-id> <instance> /eth/v1/node/identity
  panda ethnode beacon-get <network-id> <instance> /eth/v1/config/deposit_contract`).json(),
		},
		operations.EthNodeExecutionRPC.ID: {
			node("exec-rpc", "Call a read-only JSON-RPC method on an execution node", "method", "params?").long(`
Make a read-only JSON-RPC call to an execution node, such as eth_call,
eth_getLogs or debug_traceTransaction. Methods that change node state, such as
eth_sendRawTransaction, are refused.
Params should be a JSON array string.

Examples:
  panda ethnode exec-rpc <network-id> <instance> eth_blockNumber
  panda ethnode exec-rpc <network-id> <instance> eth_getBlockByNumber '["latest", false]'
  panda ethnode exec-rpc <network-id> <instance> eth_chainId`).template("{{with .result}}{{pretty .}}{{else}}{{pretty $}}{{end}}\n"),
		},
	}
}
