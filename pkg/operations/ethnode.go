package operations

import (
	"bytes"
	"encoding/json"
	"errors"
)

type EthNodeListNetworksArgs struct{}

type EthNodeArgs struct {
	Network  string `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
}

type EthNodeHeaderArgs struct {
	Network  string `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
	Slot     string `json:"slot,omitempty" pattern:"^(head|genesis|finalized|[0-9]+|0x[0-9a-fA-F]{64})$" description:"Block id as a string: slot number, 0x block root, head, finalized or genesis; defaults to head"`
}

type EthNodeFinalityArgs struct {
	Network  string `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
	StateID  string `json:"state_id,omitempty" pattern:"^(head|genesis|finalized|justified|[0-9]+|0x[0-9a-fA-F]{64})$" description:"State id: slot number, 0x state root, head, finalized, justified or genesis; defaults to head"`
}

type EthNodeBlockArgs struct {
	Network  string `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
	Block    string `json:"block,omitempty" pattern:"^(0x[0-9a-fA-F]+|latest|earliest|pending|safe|finalized)$" description:"0x-prefixed hex block number, or latest, earliest, pending, safe or finalized; defaults to latest. Decimal numbers are refused"`
	FullTx   bool   `json:"full_tx,omitempty" description:"true for full transaction objects instead of hashes; must be a JSON boolean"`
}

type EthNodeBeaconGetArgs struct {
	Network  string         `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string         `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
	Path     string         `json:"path" required:"true" passthrough:"path" description:"Beacon API path, e.g. /eth/v1/beacon/states/head/validators/0"`
	Params   map[string]any `json:"params,omitempty" description:"Query parameters as {name: value}; each value is sent as a single string"`
}

type EthNodeBeaconPostArgs struct {
	Network  string `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
	Path     string `json:"path" required:"true" passthrough:"path" description:"Beacon API path, e.g. /eth/v1/beacon/pool/attestations"`
	Body     any    `json:"body,omitempty" description:"JSON request body"`
}

type EthNodeExecutionRPCArgs struct {
	Network  string `json:"network" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Network name from ethnode.list_networks"`
	Instance string `json:"instance" required:"true" pattern:"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" description:"Node instance name from ethnode.list_networks"`
	Method   string `json:"method" required:"true" passthrough:"json-rpc method" description:"Read-only JSON-RPC method, e.g. eth_getBalance, eth_call, eth_getTransactionReceipt, debug_traceTransaction"`
	Params   []any  `json:"params,omitempty" description:"JSON-RPC params in order, e.g. [\"0xabc...\", \"latest\"]"`
}

// EthNodeNetworks lists the networks whose nodes panda can reach.
type EthNodeNetworks struct {
	Networks []EthNodeNetwork `json:"networks"`
}

type EthNodeNetwork struct {
	Name string `json:"name"`
}

// BeaconNodeSyncing is a beacon node's /eth/v1/node/syncing answer. Like it,
// every Beacon* type keeps the Beacon API's data envelope and carries integers
// as decimal strings.
type BeaconNodeSyncing struct {
	Data BeaconSyncStatus `json:"data" required:"true"`
}

type BeaconSyncStatus struct {
	HeadSlot     string `json:"head_slot" required:"true"`
	SyncDistance string `json:"sync_distance" required:"true"`
	IsSyncing    bool   `json:"is_syncing" required:"true"`
	IsOptimistic *bool  `json:"is_optimistic,omitempty"`
	ELOffline    *bool  `json:"el_offline,omitempty"`
}

type BeaconNodeVersion struct {
	Data struct {
		Version string `json:"version" required:"true"`
	} `json:"data" required:"true"`
}

// BeaconNodeHealth is the HTTP status a beacon node answered
// /eth/v1/node/health with: 200 ready, 206 syncing, 503 not ready.
type BeaconNodeHealth struct {
	StatusCode int `json:"status_code"`
}

type BeaconPeerCount struct {
	Data struct {
		Disconnected  string `json:"disconnected" required:"true"`
		Connecting    string `json:"connecting" required:"true"`
		Connected     string `json:"connected" required:"true"`
		Disconnecting string `json:"disconnecting" required:"true"`
	} `json:"data" required:"true"`
}

type BeaconPeers struct {
	Data []BeaconPeer `json:"data" required:"true"`
	Meta *struct {
		Count uint64 `json:"count" required:"true"`
	} `json:"meta,omitempty"`
}

type BeaconPeer struct {
	PeerID             string  `json:"peer_id" required:"true"`
	ENR                *string `json:"enr"`
	LastSeenP2PAddress string  `json:"last_seen_p2p_address" required:"true"`
	State              string  `json:"state" required:"true"`
	Direction          *string `json:"direction" required:"true" nullable:"true"`
}

type BeaconBlockHeader struct {
	ExecutionOptimistic *bool `json:"execution_optimistic,omitempty"`
	Finalized           *bool `json:"finalized,omitempty"`
	Data                struct {
		Root      string `json:"root" required:"true"`
		Canonical bool   `json:"canonical" required:"true"`
		Header    struct {
			Message struct {
				Slot          string `json:"slot" required:"true"`
				ProposerIndex string `json:"proposer_index" required:"true"`
				ParentRoot    string `json:"parent_root" required:"true"`
				StateRoot     string `json:"state_root" required:"true"`
				BodyRoot      string `json:"body_root" required:"true"`
			} `json:"message" required:"true"`
			Signature string `json:"signature" required:"true"`
		} `json:"header" required:"true"`
	} `json:"data" required:"true"`
}

type BeaconFinalityCheckpoints struct {
	ExecutionOptimistic *bool `json:"execution_optimistic,omitempty"`
	Finalized           *bool `json:"finalized,omitempty"`
	Data                struct {
		PreviousJustified BeaconCheckpoint `json:"previous_justified" required:"true"`
		CurrentJustified  BeaconCheckpoint `json:"current_justified" required:"true"`
		Finalized         BeaconCheckpoint `json:"finalized" required:"true"`
	} `json:"data" required:"true"`
}

type BeaconCheckpoint struct {
	Epoch string `json:"epoch" required:"true"`
	Root  string `json:"root" required:"true"`
}

// BeaconConfigSpec holds a beacon node's config and preset values by name.
// Most are strings; some, such as BLOB_SCHEDULE, are lists, so each value is
// kept as the node sent it.
type BeaconConfigSpec struct {
	Data map[string]json.RawMessage `json:"data" required:"true"`
}

type BeaconForkSchedule struct {
	Data []struct {
		PreviousVersion string `json:"previous_version" required:"true"`
		CurrentVersion  string `json:"current_version" required:"true"`
		Epoch           string `json:"epoch" required:"true"`
	} `json:"data" required:"true"`
}

type BeaconDepositContract struct {
	Data struct {
		ChainID string `json:"chain_id" required:"true"`
		Address string `json:"address" required:"true"`
	} `json:"data" required:"true"`
}

// EthBlockNumber is eth_blockNumber's result: the node's hex quantity and its
// value. EthChainID and NetPeerCount have the same shape.
type EthBlockNumber struct {
	Hex         string `json:"hex"`
	BlockNumber uint64 `json:"block_number"`
}

type EthChainID struct {
	Hex     string `json:"hex"`
	ChainID uint64 `json:"chain_id"`
}

type NetPeerCount struct {
	Hex       string `json:"hex"`
	PeerCount uint64 `json:"peer_count"`
}

type Web3ClientVersion struct {
	Version string `json:"version"`
}

// EthSyncing is eth_syncing's result: false while the node is not syncing,
// otherwise the blocks it started at, has reached and is aiming for.
type EthSyncing struct {
	Syncing       bool   `json:"-"`
	StartingBlock string `json:"startingBlock" required:"true"`
	CurrentBlock  string `json:"currentBlock" required:"true"`
	HighestBlock  string `json:"highestBlock" required:"true"`
}

type ethSyncProgress EthSyncing

func (s EthSyncing) MarshalJSON() ([]byte, error) {
	if !s.Syncing {
		return []byte("false"), nil
	}

	return json.Marshal(ethSyncProgress(s))
}

func (s *EthSyncing) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("false")) {
		*s = EthSyncing{}

		return nil
	}

	var progress ethSyncProgress
	if err := json.Unmarshal(data, &progress); err != nil {
		return err
	}

	*s = EthSyncing(progress)
	s.Syncing = true

	return nil
}

// ExecutionBlock is eth_getBlockByNumber's block. Fields a fork or a
// transaction type added are pointers, nil when the node left them out, so an
// empty list the node sent stays an empty list.
type ExecutionBlock struct {
	Number                string                 `json:"number" required:"true"`
	Hash                  *string                `json:"hash" required:"true" nullable:"true"`
	ParentHash            string                 `json:"parentHash" required:"true"`
	Nonce                 *string                `json:"nonce" required:"true" nullable:"true"`
	Sha3Uncles            string                 `json:"sha3Uncles" required:"true"`
	LogsBloom             string                 `json:"logsBloom" required:"true"`
	TransactionsRoot      string                 `json:"transactionsRoot" required:"true"`
	StateRoot             string                 `json:"stateRoot" required:"true"`
	ReceiptsRoot          string                 `json:"receiptsRoot" required:"true"`
	Miner                 *string                `json:"miner" required:"true" nullable:"true"`
	Difficulty            string                 `json:"difficulty" required:"true"`
	TotalDifficulty       *string                `json:"totalDifficulty,omitempty"`
	ExtraData             string                 `json:"extraData" required:"true"`
	Size                  string                 `json:"size" required:"true"`
	GasLimit              string                 `json:"gasLimit" required:"true"`
	GasUsed               string                 `json:"gasUsed" required:"true"`
	Timestamp             string                 `json:"timestamp" required:"true"`
	MixHash               string                 `json:"mixHash" required:"true"`
	Transactions          []ExecutionTransaction `json:"transactions" required:"true"`
	Uncles                []string               `json:"uncles" required:"true"`
	BaseFeePerGas         *string                `json:"baseFeePerGas,omitempty"`
	WithdrawalsRoot       *string                `json:"withdrawalsRoot,omitempty"`
	Withdrawals           *[]ExecutionWithdrawal `json:"withdrawals,omitempty"`
	BlobGasUsed           *string                `json:"blobGasUsed,omitempty"`
	ExcessBlobGas         *string                `json:"excessBlobGas,omitempty"`
	ParentBeaconBlockRoot *string                `json:"parentBeaconBlockRoot,omitempty"`
	RequestsHash          *string                `json:"requestsHash,omitempty"`
	BlockAccessListHash   *string                `json:"blockAccessListHash,omitempty"`
	SlotNumber            *string                `json:"slotNumber,omitempty"`
}

type ExecutionWithdrawal struct {
	Index          string `json:"index" required:"true"`
	ValidatorIndex string `json:"validatorIndex" required:"true"`
	Address        string `json:"address" required:"true"`
	Amount         string `json:"amount" required:"true"`
}

// ExecutionTransaction is one transaction of an ExecutionBlock. A block read
// without full_tx lists only hashes; such a transaction has only Hash and is
// encoded as the hash string, as the node sent it.
type ExecutionTransaction struct {
	HashOnly             bool                      `json:"-"`
	Hash                 string                    `json:"hash" required:"true"`
	Type                 string                    `json:"type" required:"true"`
	From                 string                    `json:"from" required:"true"`
	To                   *string                   `json:"to"`
	Nonce                string                    `json:"nonce" required:"true"`
	Gas                  *string                   `json:"gas,omitempty"`
	Value                *string                   `json:"value,omitempty"`
	Input                *string                   `json:"input,omitempty"`
	BlockHash            *string                   `json:"blockHash"`
	BlockNumber          *string                   `json:"blockNumber"`
	BlockTimestamp       *string                   `json:"blockTimestamp,omitempty"`
	TransactionIndex     *string                   `json:"transactionIndex"`
	ChainID              *string                   `json:"chainId,omitempty"`
	GasPrice             *string                   `json:"gasPrice,omitempty"`
	MaxFeePerGas         *string                   `json:"maxFeePerGas,omitempty"`
	MaxPriorityFeePerGas *string                   `json:"maxPriorityFeePerGas,omitempty"`
	MaxFeePerBlobGas     *string                   `json:"maxFeePerBlobGas,omitempty"`
	AccessList           *[]ExecutionAccessTuple   `json:"accessList,omitempty"`
	BlobVersionedHashes  *[]string                 `json:"blobVersionedHashes,omitempty"`
	AuthorizationList    *[]ExecutionAuthorization `json:"authorizationList,omitempty"`
	V                    *string                   `json:"v,omitempty"`
	R                    *string                   `json:"r,omitempty"`
	S                    *string                   `json:"s,omitempty"`
	YParity              *string                   `json:"yParity,omitempty"`
}

type ExecutionAccessTuple struct {
	Address     string   `json:"address" required:"true"`
	StorageKeys []string `json:"storageKeys" required:"true"`
}

type ExecutionAuthorization struct {
	ChainID string `json:"chainId" required:"true"`
	Address string `json:"address" required:"true"`
	Nonce   string `json:"nonce" required:"true"`
	YParity string `json:"yParity" required:"true"`
	R       string `json:"r" required:"true"`
	S       string `json:"s" required:"true"`
}

type executionTransaction ExecutionTransaction

func (t ExecutionTransaction) MarshalJSON() ([]byte, error) {
	if t.HashOnly {
		return json.Marshal(t.Hash)
	}

	return json.Marshal(executionTransaction(t))
}

func (t *ExecutionTransaction) UnmarshalJSON(data []byte) error {
	var hash string
	if json.Unmarshal(data, &hash) == nil {
		if hash == "" {
			return errors.New("a transaction hash is empty")
		}

		*t = ExecutionTransaction{HashOnly: true, Hash: hash}

		return nil
	}

	var full executionTransaction
	if err := json.Unmarshal(data, &full); err != nil {
		return err
	}

	*t = ExecutionTransaction(full)

	return nil
}
