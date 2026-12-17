package server

import (
	"slices"

	"github.com/ethpandaops/panda/pkg/operations"
)

type catalogOperation struct {
	ID      string           `json:"id"`
	Summary string           `json:"summary"`
	Args    []operations.Arg `json:"args,omitempty"`
	def     operations.Definition
}

func catalogEntry(def operations.Definition, args ...operations.Arg) catalogOperation {
	return catalogOperation{ID: def.ID, Summary: def.Summary, Args: args, def: def}
}

func typedEntry[A, R any](op *operations.Operation[A, R]) catalogOperation {
	return catalogEntry(op.Definition, op.Args()...)
}

func (op catalogOperation) trigger() bool {
	return op.def.Effect == operations.Trigger
}

func arg(name, typ, description string) operations.Arg {
	return operations.Arg{Name: name, Type: typ, Description: description}
}

func required(name, typ, description string) operations.Arg {
	return operations.Arg{Name: name, Type: typ, Required: true, Description: description}
}

var (
	argDatasource = required("datasource", "string", "Datasource name from datasources.list")
	argNetwork    = required("network", "string", "Network name, e.g. mainnet, hoodi, or a devnet")
	argNodeNet    = required("network", "string", "Network name from ethnode.list_networks")
	argInstance   = required("instance", "string", "Node instance name from ethnode.list_networks")
	argFork       = arg("fork", "string", "Fork name; defaults to the latest")
	argWorkflow   = required("workflow", "string", "Workflow id from workflows.list")

	argArchiveSlot      = required("slot", "integer", "Slot number, non-negative")
	argArchiveBlockRoot = required("block_root", "string", "Block root: 0x followed by 64 hex characters, e.g. from ClickHouse canonical_beacon_block")

	argCBTDatabase = arg("database", "string", "Only models in this database")

	argBenchRunID     = required("run_id", "string", "Run id from benchmarkoor.list_runs")
	argBenchSuiteHash = required("suite_hash", "string", "Suite hash from benchmarkoor.list_suites or a run's suite_hash")
	argsBenchQuery    = []operations.Arg{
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
	catalogEntry(operations.DatasourcesList.Definition),
	catalogEntry(operations.ResourcesList.Definition),
	catalogEntry(operations.ResourcesRead.Definition, required("uri", "string", "Resource URI from resources.list")),
	typedEntry(operations.ClickHouseQuery),
	catalogEntry(operations.PrometheusQuery.Definition, argDatasource, required("query", "string", "PromQL"), arg("time", "string", "RFC3339 or unix time; defaults to now")),
	catalogEntry(operations.PrometheusQueryRange.Definition, argDatasource, required("query", "string", "PromQL"), required("start", "string", "RFC3339, unix time or relative like now-1h"), required("end", "string", "RFC3339, unix time or now"), required("step", "string", "Resolution, e.g. 30s or 5m")),
	catalogEntry(operations.PrometheusGetLabels.Definition, argDatasource),
	catalogEntry(operations.PrometheusGetLabelValues.Definition, argDatasource, required("label", "string", "Label name")),
	catalogEntry(operations.NetworkList.Definition, arg("active", "boolean", "Only active networks"), arg("devnets_only", "boolean", "Only devnets")),
	catalogEntry(operations.NetworkGet.Definition, argNetwork),
	catalogEntry(operations.NetworkGroup.Definition, required("group", "string", "Devnet group name from network.list's groups, e.g. fusaka")),
	typedEntry(operations.DoraListNetworks),
	typedEntry(operations.DoraGetNetworkOverview),
	typedEntry(operations.DoraGetValidator),
	typedEntry(operations.DoraGetValidators),
	typedEntry(operations.DoraGetSlot),
	typedEntry(operations.DoraGetEpoch),
	typedEntry(operations.DoraLinkValidator),
	typedEntry(operations.DoraLinkSlot),
	typedEntry(operations.DoraLinkEpoch),
	typedEntry(operations.DoraLinkAddress),
	typedEntry(operations.DoraLinkBlock),
	typedEntry(operations.ForkyListNetworks),
	typedEntry(operations.ForkyGetNow),
	typedEntry(operations.ForkyGetSpec),
	typedEntry(operations.ForkyListFrames),
	typedEntry(operations.ForkyGetFrame),
	typedEntry(operations.ForkyListNodes),
	typedEntry(operations.ForkyListSlots),
	typedEntry(operations.ForkyListEpochs),
	typedEntry(operations.ForkyListLabels),
	typedEntry(operations.ForkyLinkFrame),
	typedEntry(operations.ForkyLinkNode),
	typedEntry(operations.TracoorListNetworks),
	typedEntry(operations.TracoorGetConfig),
	typedEntry(operations.TracoorListArtifacts),
	typedEntry(operations.TracoorCountArtifacts),
	typedEntry(operations.TracoorListUniqueValues),
	typedEntry(operations.TracoorDownloadURL),
	typedEntry(operations.TracoorLinkArtifact),
	catalogEntry(operations.BlockArchiveListNetworks.Definition, arg("active", "boolean", "true for only networks the archiver is polling, false for only those it is not; omit for all")),
	catalogEntry(operations.BlockArchiveGetBlockJSON.Definition, required("network", "string", "Network name from block_archive.list_networks"), argArchiveSlot, argArchiveBlockRoot),
	catalogEntry(operations.BlockArchiveLink.Definition, required("network", "string", "Network name from block_archive.list_networks"), argArchiveSlot, argArchiveBlockRoot),
	catalogEntry(operations.SpecsGetConstant.Definition, required("name", "string", "Constant name, e.g. SLOTS_PER_EPOCH"), argFork),
	catalogEntry(operations.SpecsListConstants.Definition, arg("prefix", "string", "Name prefix filter"), argFork),
	catalogEntry(operations.SpecsGetSpec.Definition, required("topic", "string", "Spec topic, e.g. beacon-chain or fork-choice"), argFork),
	catalogEntry(operations.EthNodeListNetworks.Definition),
	catalogEntry(operations.EthNodeGetNodeSyncing.Definition, argNodeNet, argInstance),
	catalogEntry(operations.EthNodeGetFinalityCheckpoints.Definition, argNodeNet, argInstance, arg("state_id", "string", "State id; defaults to head")),
	catalogEntry(operations.EthNodeGetPeerCount.Definition, argNodeNet, argInstance),
	catalogEntry(operations.EthNodeEthBlockNumber.Definition, argNodeNet, argInstance),
	catalogEntry(operations.EthNodeGetNodeVersion.Definition, argNodeNet, argInstance),
	catalogEntry(operations.EthNodeGetNodeHealth.Definition, argNodeNet, argInstance),
	catalogEntry(operations.EthNodeGetPeers.Definition, argNodeNet, argInstance),
	catalogEntry(operations.EthNodeGetBeaconHeaders.Definition, argNodeNet, argInstance, arg("slot", "string", "Block id as a string: slot number, 0x block root, head, finalized or genesis; defaults to head")),
	catalogEntry(operations.EthNodeGetConfigSpec.Definition, argNodeNet, argInstance),
	catalogEntry(operations.EthNodeGetForkSchedule.Definition, argNodeNet, argInstance),
	catalogEntry(operations.EthNodeGetDepositContract.Definition, argNodeNet, argInstance),
	catalogEntry(operations.EthNodeEthSyncing.Definition, argNodeNet, argInstance),
	catalogEntry(operations.EthNodeEthChainID.Definition, argNodeNet, argInstance),
	catalogEntry(operations.EthNodeEthGetBlockByNumber.Definition, argNodeNet, argInstance, arg("block", "string", "0x-prefixed hex block number, or latest, earliest, pending, safe or finalized; defaults to latest. Decimal numbers are not converted"), arg("full_tx", "boolean", "true for full transaction objects instead of hashes; must be a JSON boolean")),
	catalogEntry(operations.EthNodeNetPeerCount.Definition, argNodeNet, argInstance),
	catalogEntry(operations.EthNodeBeaconGet.Definition, argNodeNet, argInstance, required("path", "string", "Beacon API path, e.g. /eth/v1/beacon/states/head/validators/0"), arg("params", "object", "Query parameters as {name: value}; each value is sent as a single string")),
	catalogEntry(operations.EthNodeExecutionRPC.Definition, argNodeNet, argInstance, required("method", "string", "Read-only JSON-RPC method, e.g. eth_getBalance, eth_call, eth_getTransactionReceipt, debug_traceTransaction"), arg("params", "array", "JSON-RPC params in order, e.g. [\"0xabc...\", \"latest\"]")),
	catalogEntry(operations.CBTListNetworks.Definition),
	catalogEntry(operations.CBTListModels.Definition, argNetwork),
	catalogEntry(operations.CBTListExternalModels.Definition, argNetwork, argCBTDatabase),
	catalogEntry(operations.CBTGetExternalModel.Definition, argNetwork, required("id", "string", "Model id as database.table, e.g. default.canonical_beacon_block")),
	catalogEntry(operations.CBTGetExternalBounds.Definition, argNetwork, arg("id", "string", "Model id as database.table; omit for every external model")),
	catalogEntry(operations.CBTListTransformations.Definition, argNetwork, argCBTDatabase, arg("type", "string", "Only this type: scheduled or incremental"), arg("status", "string", "Only this status: success, failed, running or pending")),
	catalogEntry(operations.CBTGetTransformation.Definition, argNetwork, required("id", "string", "Transformation id as database.table, e.g. mainnet.fct_block")),
	catalogEntry(operations.CBTGetTransformationCoverage.Definition, argNetwork, arg("id", "string", "Transformation id as database.table; omit for every transformation"), arg("database", "string", "Only transformations in this database; ignored when id is set")),
	catalogEntry(operations.CBTDebugCoverage.Definition, argNetwork, required("id", "string", "Transformation id as database.table"), required("position", "integer", "Position in the model's interval unit: unix seconds for slot-based models, block number for block-based ones")),
	catalogEntry(operations.CBTGetScheduledRuns.Definition, argNetwork, arg("id", "string", "Transformation id as database.table; omit for every scheduled transformation"), arg("database", "string", "Only transformations in this database; ignored when id is set")),
	catalogEntry(operations.CBTGetIntervalTypes.Definition, argNetwork),
	catalogEntry(operations.CBTLinkModel.Definition, argNetwork, required("id", "string", "Model id as database.table")),
	catalogEntry(operations.BenchmarkoorGetIndex.Definition, argDatasource),
	catalogEntry(operations.BenchmarkoorListRuns.Definition, slices.Concat(argsBenchQuery, []operations.Arg{argBenchRunFilter, argBenchClientFilter, arg("status", "string", "Only runs with this status: running, completed, failed, container_died, cancelled or timeout"), argBenchSuiteFilter})...),
	catalogEntry(operations.BenchmarkoorGetRun.Definition, argDatasource, argBenchRunID),
	catalogEntry(operations.BenchmarkoorListLiveRuns.Definition, argDatasource),
	catalogEntry(operations.BenchmarkoorListSuites.Definition, slices.Concat(argsBenchQuery, []operations.Arg{argBenchSuiteFilter})...),
	catalogEntry(operations.BenchmarkoorGetSuiteStats.Definition, argDatasource, argBenchSuiteHash, arg("max_runs_per_client", "integer", "Only each client's most recent N runs; omit or 0 for all")),
	catalogEntry(operations.BenchmarkoorQueryTestStats.Definition, slices.Concat(argsBenchQuery, []operations.Arg{argBenchRunFilter, argBenchClientFilter, argBenchTestNameFilter, argBenchSuiteFilter})...),
	catalogEntry(operations.BenchmarkoorQueryBlockLogs.Definition, slices.Concat(argsBenchQuery, []operations.Arg{argBenchRunFilter, argBenchClientFilter, argBenchTestNameFilter, argBenchSuiteFilter})...),
	catalogEntry(operations.BenchmarkoorGetFile.Definition, argDatasource, required("path", "string", "Storage path relative to a discovery path, e.g. <discovery_path>/runs/<run_id>/result.json; must not contain ..")),
	catalogEntry(operations.BenchmarkoorLinkRun.Definition, argDatasource, argBenchRunID),
	catalogEntry(operations.BenchmarkoorLinkSuite.Definition, argDatasource, argBenchSuiteHash),
	catalogEntry(operations.WorkflowsList.Definition),
	catalogEntry(operations.WorkflowsRunStatus.Definition, argWorkflow, required("run_id", "integer", "Run id from workflows.dispatch")),
	catalogEntry(operations.WorkflowsDispatch.Definition, argWorkflow, arg("inputs", "object", "Workflow inputs as listed by workflows.list")),
	typedEntry(operations.EVMFaucetStart),
	typedEntry(operations.EVMFaucetStatus),
	catalogEntry(operations.UploadsCreate.Definition, required("name", "string", "File name with extension, e.g. report.html, notes.md or logs.tar.gz; markdown is rendered to HTML"), arg("content", "string", "The file's content, for a small file. Omit it to get a one-time upload_url and send the file from disk with an HTTP PUT, up to 100 MB"), arg("encoding", "string", "base64 when content is base64-encoded binary, e.g. an image")),
}, devnetServiceOperations())

func catalogOperationByID(id string) (catalogOperation, bool) {
	for _, op := range operationCatalog {
		if op.ID == id {
			return op, true
		}
	}

	return catalogOperation{}, false
}
