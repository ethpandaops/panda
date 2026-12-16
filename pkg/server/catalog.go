package server

import (
	"net/http"
	"net/http/httptest"
	"slices"

	"github.com/ethpandaops/panda/pkg/proxy"
)

type operationArg struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Required    bool     `json:"required,omitempty"`
	Description string   `json:"description,omitempty"`
	Enum        []string `json:"enum,omitempty"`
}

type resourceKind int

const (
	resourcePublic resourceKind = iota
	resourceDatasource
	resourceNode
	resourceWorkflow
	resourceFeature
)

type catalogOperation struct {
	ID           string         `json:"id"`
	Summary      string         `json:"summary"`
	Args         []operationArg `json:"args,omitempty"`
	Trigger      bool           `json:"-"`
	run          func(s *service, r *http.Request, args map[string]any) (*httptest.ResponseRecorder, error)
	resource     resourceKind
	resourceName string
}

func datasourceOp(typ string, op catalogOperation) catalogOperation {
	op.resource, op.resourceName = resourceDatasource, typ

	return op
}

func nodeOp(op catalogOperation) catalogOperation {
	op.resource = resourceNode

	return op
}

func workflowOp(op catalogOperation) catalogOperation {
	op.resource = resourceWorkflow

	return op
}

func featureOp(feature string, op catalogOperation) catalogOperation {
	op.resource, op.resourceName = resourceFeature, feature

	return op
}

func arg(name, typ, description string) operationArg {
	return operationArg{Name: name, Type: typ, Description: description}
}

func required(name, typ, description string) operationArg {
	return operationArg{Name: name, Type: typ, Required: true, Description: description}
}

var (
	argDatasource = required("datasource", "string", "Datasource name from datasources.list")
	argNetwork    = required("network", "string", "Network name, e.g. mainnet, hoodi, or a devnet")
	argNodeNet    = required("network", "string", "Network name from ethnode.list_networks")
	argInstance   = required("instance", "string", "Node instance name from ethnode.list_networks")
	argFork       = arg("fork", "string", "Fork name; defaults to the latest")
	argWorkflow   = required("workflow", "string", "Workflow id from workflows.list")

	argDoraValidator = required("index_or_pubkey", "string", "Validator index or public key, as a string")
	argDoraSlot      = required("slot_or_hash", "string", "Slot number or block root, as a string")
	argDoraEpoch     = required("epoch", "string", "Epoch number, as a string")

	argForkyFrameID = required("frame_id", "string", "Frame id from forky.list_frames")
	argsForkyFilter = []operationArg{
		argNetwork,
		arg("node", "string", "Only frames from this node name"),
		arg("slot", "integer", "Only frames captured at this wall-clock slot"),
		arg("epoch", "integer", "Only frames captured in this wall-clock epoch"),
		arg("labels", "array", "Label strings; only frames carrying all of them"),
		arg("consensus_client", "string", "Only frames from this consensus client, e.g. lighthouse"),
		arg("event_source", "string", "Only frames from this source: beacon_node, xatu_polling or xatu_reorg_event"),
		arg("before", "string", "Only frames fetched at or before this RFC 3339 time"),
		arg("after", "string", "Only frames fetched at or after this RFC 3339 time; set it or slot, as unfiltered listings can time out"),
		arg("offset", "integer", "Rows to skip; defaults to 0"),
		arg("limit", "integer", "Maximum rows; defaults to 100"),
	}

	argTracoorArtifact = operationArg{
		Name:        "artifact",
		Type:        "string",
		Required:    true,
		Description: "Artifact type: beacon states, beacon blocks, invalid (bad) beacon blocks, invalid beacon blobs, execution block traces, invalid execution blocks",
		Enum:        []string{"beacon_state", "beacon_block", "beacon_bad_block", "beacon_bad_blob", "execution_block_trace", "execution_bad_block"},
	}
	argsTracoorFilter = []operationArg{
		argNetwork,
		argTracoorArtifact,
		arg("node", "string", "Only captures from this node name"),
		arg("node_version", "string", "Only captures from this client version string"),
		arg("before", "string", "Only captures fetched at or before this RFC 3339 time"),
		arg("after", "string", "Only captures fetched at or after this RFC 3339 time"),
		arg("beacon_implementation", "string", "beacon_* artifacts only: consensus client, e.g. lighthouse"),
		arg("slot", "integer", "beacon_* artifacts only: slot"),
		arg("epoch", "integer", "beacon_* artifacts only: epoch"),
		arg("state_root", "string", "beacon_state only: state root"),
		arg("block_root", "string", "beacon_block, beacon_bad_block and beacon_bad_blob only: block root"),
		arg("index", "integer", "beacon_bad_blob only: blob index"),
		arg("execution_implementation", "string", "execution_* artifacts only: execution client, e.g. geth"),
		arg("block_number", "integer", "execution_* artifacts only: block number"),
		arg("block_hash", "string", "execution_* artifacts only: block hash"),
		arg("block_extra_data", "string", "execution_bad_block only: block extra-data string"),
	}

	argArchiveSlot      = required("slot", "integer", "Slot number, non-negative")
	argArchiveBlockRoot = required("block_root", "string", "Block root: 0x followed by 64 hex characters, e.g. from ClickHouse canonical_beacon_block")

	argCBTDatabase = arg("database", "string", "Only models in this database")

	argBenchRunID     = required("run_id", "string", "Run id from benchmarkoor.list_runs")
	argBenchSuiteHash = required("suite_hash", "string", "Suite hash from benchmarkoor.list_suites or a run's suite_hash")
	argsBenchQuery    = []operationArg{
		argDatasource,
		arg("limit", "integer", "Maximum rows; the server defaults to 100, max 10000"),
		arg("offset", "integer", "Rows to skip"),
		arg("select", "string", "Comma-separated columns to return"),
		arg("order", "string", "Comma-separated sort directives, column.asc or column.desc, e.g. timestamp.desc"),
		arg("filters", "object", "Column filters as {column: \"operator.value\"}, PostgREST style, e.g. {\"tests_failed\": \"gt.0\"} or {\"client\": \"eq.geth\"}; columns are lowercase snake_case and cannot be limit, offset, select or order"),
	}
	argBenchClientFilter   = arg("client", "string", "Only rows for this execution client, e.g. geth, reth, nethermind, besu, erigon")
	argBenchRunFilter      = arg("run_id", "string", "Only rows for this run id")
	argBenchSuiteFilter    = arg("suite_hash", "string", "Only rows for this suite hash")
	argBenchTestNameFilter = arg("test_name", "string", "Only rows for this test name")
)

var operationCatalog = slices.Concat([]catalogOperation{
	{ID: "datasources.list", Summary: "List the datasources you can query, such as ClickHouse databases and Prometheus servers, with what data each holds", run: runDatasourceList},
	{ID: "resources.list", Summary: "List readable docs: dataset guides, ClickHouse tables and their schemas, and runbooks", run: runResourceList},
	{ID: "resources.read", Summary: "Read a doc by URI, such as a dataset guide or a table's columns; ClickHouse tables are listed at clickhouse://tables/<datasource> and described at clickhouse://tables/<datasource>/<database>/<table>", Args: []operationArg{required("uri", "string", "Resource URI from resources.list")}, run: runResourceRead},
	datasourceOp("clickhouse", catalogOperation{ID: "clickhouse.query", Summary: "Run read-only SQL on a ClickHouse datasource, the store of historical Ethereum data such as blocks, proposers, attestations, validators, transactions and network events; returns tab-separated rows with a header unless format selects another text output", Args: []operationArg{argDatasource, required("sql", "string", "SQL; filter by partition keys and add LIMIT"), arg("parameters", "object", "Query parameters, referenced as {name:Type} in the SQL"), arg("format", "string", "Text output format: TabSeparatedWithNames (default), CSVWithNames, JSONEachRow, or JSONCompactEachRowWithNamesAndTypes; binary formats (ArrowStream, Parquet) are CLI-only — fetch them with `panda clickhouse query ... --format` redirected to a file")}}),
	datasourceOp("prometheus", catalogOperation{ID: "prometheus.query", Summary: "Run an instant PromQL query on a Prometheus datasource of node and infrastructure metrics", Args: []operationArg{argDatasource, required("query", "string", "PromQL"), arg("time", "string", "RFC3339 or unix time; defaults to now")}}),
	datasourceOp("prometheus", catalogOperation{ID: "prometheus.query_range", Summary: "Run a PromQL query over a time range on a Prometheus datasource, for trends of node and infrastructure metrics", Args: []operationArg{argDatasource, required("query", "string", "PromQL"), required("start", "string", "RFC3339, unix time or relative like now-1h"), required("end", "string", "RFC3339, unix time or now"), required("step", "string", "Resolution, e.g. 30s or 5m")}}),
	datasourceOp("prometheus", catalogOperation{ID: "prometheus.get_labels", Summary: "List the label names of Prometheus metrics", Args: []operationArg{argDatasource}}),
	datasourceOp("prometheus", catalogOperation{ID: "prometheus.get_label_values", Summary: "List the values a Prometheus metric label takes", Args: []operationArg{argDatasource, required("label", "string", "Label name")}}),
	{ID: "network.list", Summary: "List Ethereum mainnet, testnets and devnets with chain id, status and devnet group", Args: []operationArg{arg("active", "boolean", "Only active networks"), arg("devnets_only", "boolean", "Only devnets")}},
	{ID: "network.get", Summary: "Get a network's configuration: chain id, genesis time, fork schedule with activation epochs and minimum client versions, blob schedule, and service endpoints", Args: []operationArg{argNetwork}},
	{ID: "network.group", Summary: "List the devnets in a devnet group with their chain id and status", Args: []operationArg{required("group", "string", "Devnet group name from network.list's groups, e.g. fusaka")}},
	{ID: "dora.list_networks", Summary: "List networks with a Dora explorer"},
	{ID: "dora.get_network_overview", Summary: "Get a network's current epoch, finality and validator counts from Dora", Args: []operationArg{argNetwork}},
	{ID: "dora.get_validator", Summary: "Get one validator from the Dora explorer: status, balance, effective balance, activation and exit epochs, withdrawal credentials", Args: []operationArg{argNetwork, argDoraValidator}},
	{ID: "dora.get_validators", Summary: "List validators from Dora with index, pubkey, balance, status, activation/exit epochs and withdrawal address; returns the first page only", Args: []operationArg{argNetwork, arg("limit", "integer", "Maximum validators; defaults to 100, Dora caps it at 1000"), arg("status", "string", "Comma-separated validator statuses, e.g. active_ongoing,exited_slashed (pending_initialized, pending_queued, active_ongoing, active_exiting, active_slashed, exited_unslashed, exited_slashed, withdrawal_possible, withdrawal_done)")}},
	{ID: "dora.get_slot", Summary: "Get a slot from the Dora explorer: proposer, block root, graffiti, attestation and slashing counts, and the execution payload's block number, gas and transactions", Args: []operationArg{argNetwork, argDoraSlot}},
	{ID: "dora.get_epoch", Summary: "Get an epoch from the Dora explorer: proposed, missed and orphaned blocks, participation rate, finalization, validator count and balances", Args: []operationArg{argNetwork, argDoraEpoch}},
	{ID: "dora.link_validator", Summary: "Get a Dora explorer URL for a validator", Args: []operationArg{argNetwork, argDoraValidator}},
	{ID: "dora.link_slot", Summary: "Get a Dora explorer URL for a slot or beacon block root", Args: []operationArg{argNetwork, argDoraSlot}},
	{ID: "dora.link_epoch", Summary: "Get a Dora explorer URL for an epoch", Args: []operationArg{argNetwork, argDoraEpoch}},
	{ID: "dora.link_address", Summary: "Get a Dora explorer URL for an execution address", Args: []operationArg{argNetwork, required("address", "string", "0x-prefixed execution address")}},
	{ID: "dora.link_block", Summary: "Get a Dora explorer URL for an execution block by number or hash", Args: []operationArg{argNetwork, required("number_or_hash", "string", "Execution block number or block hash, as a string")}},
	{ID: "forky.list_networks", Summary: "List networks with a Forky fork choice snapshot service"},
	{ID: "forky.get_now", Summary: "Get a network's current wall-clock slot and epoch from Forky", Args: []operationArg{argNetwork}},
	{ID: "forky.get_spec", Summary: "Get the chain spec Forky uses for a network: seconds per slot, slots per epoch, genesis time", Args: []operationArg{argNetwork}},
	{ID: "forky.list_frames", Summary: "List fork choice snapshot (frame) metadata: id, node, consensus client, event source, wall-clock slot, fetch time; with total", Args: argsForkyFilter},
	{ID: "forky.get_frame", Summary: "Get a full fork choice snapshot (frame) as JSON: its metadata and the node's fork choice dump of blocks, weights and checkpoints", Args: []operationArg{argNetwork, argForkyFrameID}},
	{ID: "forky.list_nodes", Summary: "List beacon node names that have fork choice snapshots matching a filter; with total", Args: argsForkyFilter},
	{ID: "forky.list_slots", Summary: "List wall-clock slots that have fork choice snapshots matching a filter; with total", Args: argsForkyFilter},
	{ID: "forky.list_epochs", Summary: "List wall-clock epochs that have fork choice snapshots matching a filter; with total", Args: argsForkyFilter},
	{ID: "forky.list_labels", Summary: "List labels on fork choice snapshots matching a filter; with total", Args: argsForkyFilter},
	{ID: "forky.link_frame", Summary: "Get a Forky UI URL for a fork choice snapshot (frame)", Args: []operationArg{argNetwork, argForkyFrameID}},
	{ID: "forky.link_node", Summary: "Get a Forky UI URL for a beacon node's fork choice snapshots", Args: []operationArg{argNetwork, required("node", "string", "Node name from forky.list_nodes; may contain /")}},
	{ID: "tracoor.list_networks", Summary: "List networks with a Tracoor instance storing beacon states, beacon blocks and execution traces, including invalid ones"},
	{ID: "tracoor.get_config", Summary: "Get a Tracoor instance's Ethereum network config and tool settings", Args: []operationArg{argNetwork}},
	{ID: "tracoor.list_artifacts", Summary: "List Tracoor captures of beacon states, beacon blocks, invalid (bad) blocks and blobs, or execution block traces; returns ids, node, slot or block, fetch time", Args: slices.Concat(argsTracoorFilter, []operationArg{arg("id", "string", "Capture id; returns just that capture"), arg("limit", "integer", "Maximum captures; defaults to 100"), arg("offset", "integer", "Captures to skip; defaults to 0"), arg("order_by", "string", "Sort order, e.g. fetched_at ASC; Tracoor defaults to fetched_at DESC")})},
	{ID: "tracoor.count_artifacts", Summary: "Count Tracoor captures of beacon states, beacon blocks, invalid (bad) blocks and blobs, or execution block traces", Args: argsTracoorFilter},
	{ID: "tracoor.list_unique_values", Summary: "List the distinct values of fields (nodes, clients, versions, slots, blocks) across Tracoor captures of one artifact type", Args: []operationArg{argNetwork, argTracoorArtifact, required("fields", "array", "Field names. beacon_state: node, slot, epoch, state_root, node_version, network, beacon_implementation. beacon_block and beacon_bad_block: the same with block_root instead of state_root. beacon_bad_blob: as beacon_block plus index. execution_block_trace: node, block_hash, block_number, network, node_version, execution_implementation. execution_bad_block: as execution_block_trace plus block_extra_data")}},
	{ID: "tracoor.download_url", Summary: "Get the download URL of a Tracoor capture's raw bytes (SSZ or JSON, possibly gzip-compressed)", Args: []operationArg{argNetwork, argTracoorArtifact, required("id", "string", "Capture id from tracoor.list_artifacts")}},
	{ID: "tracoor.link_artifact", Summary: "Get a Tracoor UI URL for one capture, or for the listing of an artifact type", Args: []operationArg{argNetwork, argTracoorArtifact, arg("id", "string", "Capture id from tracoor.list_artifacts; omit to link the listing")}},
	{ID: "block_archive.list_networks", Summary: "List networks the block archive stores canonical beacon blocks for, with status, source and chain id", Args: []operationArg{arg("active", "boolean", "true for only networks the archiver is polling, false for only those it is not; omit for all")}},
	{ID: "block_archive.get_block_json", Summary: "Get an archived canonical beacon block as decoded JSON (body, execution payload, blob KZG commitments) by slot and block root", Args: []operationArg{required("network", "string", "Network name from block_archive.list_networks"), argArchiveSlot, argArchiveBlockRoot}},
	{ID: "block_archive.link", Summary: "Get the block archive URL of a slot's directory and the SSZ download URL of a beacon block", Args: []operationArg{required("network", "string", "Network name from block_archive.list_networks"), argArchiveSlot, argArchiveBlockRoot}},
	{ID: "specs.get_constant", Summary: "Get the value of a consensus-spec constant, preset or configuration variable for a fork", Args: []operationArg{required("name", "string", "Constant name, e.g. SLOTS_PER_EPOCH"), argFork}},
	{ID: "specs.list_constants", Summary: "List consensus-spec constants, presets and configuration variables with their values", Args: []operationArg{arg("prefix", "string", "Name prefix filter"), argFork}},
	{ID: "specs.get_spec", Summary: "Read a consensus-spec document for a fork, such as the beacon chain, fork choice or networking spec", Args: []operationArg{required("topic", "string", "Spec topic, e.g. beacon-chain or fork-choice"), argFork}},
	nodeOp(catalogOperation{ID: "ethnode.list_networks", Summary: "List networks and node instances you can read"}),
	nodeOp(catalogOperation{ID: "ethnode.get_node_syncing", Summary: "Get a beacon node's sync status", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.get_finality_checkpoints", Summary: "Get finality checkpoints from a beacon node", Args: []operationArg{argNodeNet, argInstance, arg("state_id", "string", "State id; defaults to head")}}),
	nodeOp(catalogOperation{ID: "ethnode.get_peer_count", Summary: "Get a beacon node's peer count", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.eth_block_number", Summary: "Get an execution node's latest block number", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.get_node_version", Summary: "Get a beacon node's client name and version", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.get_node_health", Summary: "Get a beacon node's health as the HTTP status code of /eth/v1/node/health: 200 ready, 206 syncing, 503 not ready", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.get_peers", Summary: "List a beacon node's peers with peer id, address, state and direction", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.get_beacon_headers", Summary: "Get a beacon block header from a beacon node: slot, proposer, parent, state and body roots", Args: []operationArg{argNodeNet, argInstance, arg("slot", "string", "Block id as a string: slot number, 0x block root, head, finalized or genesis; defaults to head")}}),
	nodeOp(catalogOperation{ID: "ethnode.get_config_spec", Summary: "Get the chain config and preset values a beacon node runs with", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.get_fork_schedule", Summary: "Get a beacon node's fork schedule: fork versions and activation epochs", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.get_deposit_contract", Summary: "Get the deposit contract address and chain id a beacon node uses", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.eth_syncing", Summary: "Get an execution node's sync status: false, or current, highest and starting block", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.eth_chain_id", Summary: "Get an execution node's chain id", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.eth_get_block_by_number", Summary: "Get an execution block from an execution node by number or tag: hash, gas used, transactions", Args: []operationArg{argNodeNet, argInstance, arg("block", "string", "0x-prefixed hex block number, or latest, earliest, pending, safe or finalized; defaults to latest. Decimal numbers are not converted"), arg("full_tx", "boolean", "true for full transaction objects instead of hashes; must be a JSON boolean")}}),
	nodeOp(catalogOperation{ID: "ethnode.net_peer_count", Summary: "Get an execution node's peer count", Args: []operationArg{argNodeNet, argInstance}}),
	nodeOp(catalogOperation{ID: "ethnode.beacon_get", Summary: "Send a GET request to any beacon node API path and return the raw response; GET only", Args: []operationArg{argNodeNet, argInstance, required("path", "string", "Beacon API path, e.g. /eth/v1/beacon/states/head/validators/0"), arg("params", "object", "Query parameters as {name: value}; each value is sent as a single string")}}),
	nodeOp(catalogOperation{ID: "ethnode.execution_rpc", Summary: "Call a read-only JSON-RPC method on an execution node and return the raw JSON-RPC response; write methods are refused", Args: []operationArg{argNodeNet, argInstance, required("method", "string", "Read-only JSON-RPC method, e.g. eth_getBalance, eth_call, eth_getTransactionReceipt, debug_traceTransaction"), arg("params", "array", "JSON-RPC params in order, e.g. [\"0xabc...\", \"latest\"]")}}),
	{ID: "cbt.list_networks", Summary: "List networks with a CBT instance"},
	{ID: "cbt.list_models", Summary: "List a network's CBT models, both external source tables and transformations, with database and type", Args: []operationArg{argNetwork}},
	{ID: "cbt.list_external_models", Summary: "List CBT external source models (raw tables the transformations read)", Args: []operationArg{argNetwork, argCBTDatabase}},
	{ID: "cbt.get_external_model", Summary: "Get a CBT external source model's definition", Args: []operationArg{argNetwork, required("id", "string", "Model id as database.table, e.g. default.canonical_beacon_block")}},
	{ID: "cbt.get_external_bounds", Summary: "Get the min and max available positions of CBT external source tables", Args: []operationArg{argNetwork, arg("id", "string", "Model id as database.table; omit for every external model")}},
	{ID: "cbt.list_transformations", Summary: "List CBT transformations with their type and status", Args: []operationArg{argNetwork, argCBTDatabase, arg("type", "string", "Only this type: scheduled or incremental"), arg("status", "string", "Only this status: success, failed, running or pending")}},
	{ID: "cbt.get_transformation", Summary: "Get a CBT transformation model's definition: SQL, schedules, dependencies", Args: []operationArg{argNetwork, required("id", "string", "Transformation id as database.table, e.g. mainnet.fct_block")}},
	{ID: "cbt.get_transformation_coverage", Summary: "Get the processed (position, interval) ranges of incremental CBT transformations, to find gaps", Args: []operationArg{argNetwork, arg("id", "string", "Transformation id as database.table; omit for every transformation"), arg("database", "string", "Only transformations in this database; ignored when id is set")}},
	{ID: "cbt.debug_coverage", Summary: "Explain whether a CBT transformation can process a position and which dependency bounds or gaps block it", Args: []operationArg{argNetwork, required("id", "string", "Transformation id as database.table"), required("position", "integer", "Position in the model's interval unit: unix seconds for slot-based models, block number for block-based ones")}},
	{ID: "cbt.get_scheduled_runs", Summary: "Get the last run times of scheduled CBT transformations", Args: []operationArg{argNetwork, arg("id", "string", "Transformation id as database.table; omit for every scheduled transformation"), arg("database", "string", "Only transformations in this database; ignored when id is set")}},
	{ID: "cbt.get_interval_types", Summary: "Get CBT interval type definitions that map positions to units such as slots, blocks and time", Args: []operationArg{argNetwork}},
	{ID: "cbt.link_model", Summary: "Get a CBT UI URL for a model", Args: []operationArg{argNetwork, required("id", "string", "Model id as database.table")}},
	datasourceOp("benchmarkoor", catalogOperation{ID: "benchmarkoor.get_index", Summary: "List every indexed execution client benchmark run across discovery paths, newest first, with its discovery_path", Args: []operationArg{argDatasource}}),
	datasourceOp("benchmarkoor", catalogOperation{ID: "benchmarkoor.list_runs", Summary: "Query execution client benchmark runs: client, image, status, suite hash, tests passed and failed, timestamps", Args: slices.Concat(argsBenchQuery, []operationArg{argBenchRunFilter, argBenchClientFilter, arg("status", "string", "Only runs with this status: running, completed, failed, container_died, cancelled or timeout"), argBenchSuiteFilter})}),
	datasourceOp("benchmarkoor", catalogOperation{ID: "benchmarkoor.get_run", Summary: "Get one execution client benchmark run with per-step gas and duration summaries", Args: []operationArg{argDatasource, argBenchRunID}}),
	datasourceOp("benchmarkoor", catalogOperation{ID: "benchmarkoor.list_live_runs", Summary: "List execution client benchmark runs executing now with live pass counts", Args: []operationArg{argDatasource}}),
	datasourceOp("benchmarkoor", catalogOperation{ID: "benchmarkoor.list_suites", Summary: "Query benchmark suites, the test sets runs share by suite hash", Args: slices.Concat(argsBenchQuery, []operationArg{argBenchSuiteFilter})}),
	datasourceOp("benchmarkoor", catalogOperation{ID: "benchmarkoor.get_suite_stats", Summary: "Get per-test duration statistics of a benchmark suite across clients' runs, to compare execution clients on the same workload", Args: []operationArg{argDatasource, argBenchSuiteHash, arg("max_runs_per_client", "integer", "Only each client's most recent N runs; omit or 0 for all")}}),
	datasourceOp("benchmarkoor", catalogOperation{ID: "benchmarkoor.query_test_stats", Summary: "Query per-test benchmark results: gas used, time and throughput (MGas/s) per run, client and test", Args: slices.Concat(argsBenchQuery, []operationArg{argBenchRunFilter, argBenchClientFilter, argBenchTestNameFilter, argBenchSuiteFilter})}),
	datasourceOp("benchmarkoor", catalogOperation{ID: "benchmarkoor.query_block_logs", Summary: "Query per-block execution client timing from benchmarks: execution, state read, state hash, commit, cache hit rates", Args: slices.Concat(argsBenchQuery, []operationArg{argBenchRunFilter, argBenchClientFilter, argBenchTestNameFilter, argBenchSuiteFilter})}),
	datasourceOp("benchmarkoor", catalogOperation{ID: "benchmarkoor.get_file", Summary: "Get a stored benchmark result file such as a run's result.json; S3-backed instances return {\"url\": presigned URL} instead of the content", Args: []operationArg{argDatasource, required("path", "string", "Storage path relative to a discovery path, e.g. <discovery_path>/runs/<run_id>/result.json; must not contain ..")}}),
	datasourceOp("benchmarkoor", catalogOperation{ID: "benchmarkoor.link_run", Summary: "Get a benchmarkoor UI URL for a benchmark run", Args: []operationArg{argDatasource, argBenchRunID}}),
	datasourceOp("benchmarkoor", catalogOperation{ID: "benchmarkoor.link_suite", Summary: "Get a benchmarkoor UI URL for a benchmark suite", Args: []operationArg{argDatasource, argBenchSuiteHash}}),
	workflowOp(catalogOperation{ID: "workflows.list", Summary: "List the GitHub workflows you may start, with their inputs", run: runWorkflowList}),
	workflowOp(catalogOperation{ID: "workflows.run_status", Summary: "Get the status of a workflow run", Args: []operationArg{argWorkflow, required("run_id", "integer", "Run id from workflows.dispatch")}, run: runWorkflowStatus}),
	workflowOp(catalogOperation{ID: "workflows.dispatch", Summary: "Start an allowlisted GitHub workflow", Args: []operationArg{argWorkflow, arg("inputs", "object", "Workflow inputs as listed by workflows.list")}, Trigger: true, run: runWorkflowDispatch}),
	featureOp(proxy.FeatureFaucet, catalogOperation{ID: "evm.faucet_start", Summary: "Start a faucet claim of test ETH to an address on a testnet or devnet; returns a job to follow with evm.faucet_status", Args: []operationArg{argNetwork, required("address", "string", "0x-prefixed address to fund"), arg("amount_wei", "string", "Exact payout as decimal wei; defaults to the faucet minimum"), arg("request_id", "string", "Your id for this claim; retrying with it returns the same job instead of starting another")}, Trigger: true}),
	featureOp(proxy.FeatureFaucet, catalogOperation{ID: "evm.faucet_status", Summary: "Get a faucet claim's progress, claim transaction and receipt", Args: []operationArg{required("job_id", "string", "Job id from evm.faucet_start")}}),
	featureOp(proxy.FeatureUploads, catalogOperation{ID: "uploads.create", Summary: "Upload a file (report, chart, logs, notes) as a private preview; your person makes it public from the preview page", Args: []operationArg{required("name", "string", "File name with extension, e.g. report.html, notes.md or logs.tar.gz; markdown is rendered to HTML"), arg("content", "string", "The file's content, for a small file. Omit it to get a one-time upload_url and send the file from disk with an HTTP PUT, up to 100 MB"), arg("encoding", "string", "base64 when content is base64-encoded binary, e.g. an image")}, Trigger: true, run: runUploadCreate}),
}, devnetServiceOperations())

func catalogOperationByID(id string) (catalogOperation, bool) {
	for _, op := range operationCatalog {
		if op.ID == id {
			return op, true
		}
	}

	return catalogOperation{}, false
}
