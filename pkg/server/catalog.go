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
)

var operationCatalog = slices.Concat([]catalogOperation{
	typedEntry(operations.DatasourcesList),
	typedEntry(operations.ResourcesList),
	typedEntry(operations.ResourcesRead),
	typedEntry(operations.ClickHouseQuery),
	typedEntry(operations.PrometheusQuery),
	typedEntry(operations.PrometheusQueryRange),
	typedEntry(operations.PrometheusGetLabels),
	typedEntry(operations.PrometheusGetLabelValues),
	typedEntry(operations.NetworkList),
	typedEntry(operations.NetworkGet),
	typedEntry(operations.NetworkGroup),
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
	typedEntry(operations.BlockArchiveListNetworks),
	typedEntry(operations.BlockArchiveGetBlockJSON),
	typedEntry(operations.BlockArchiveLink),
	typedEntry(operations.SpecsGetConstant),
	typedEntry(operations.SpecsListConstants),
	typedEntry(operations.SpecsGetSpec),
	typedEntry(operations.EthNodeListNetworks),
	typedEntry(operations.EthNodeGetNodeSyncing),
	typedEntry(operations.EthNodeGetFinalityCheckpoints),
	typedEntry(operations.EthNodeGetPeerCount),
	typedEntry(operations.EthNodeEthBlockNumber),
	typedEntry(operations.EthNodeGetNodeVersion),
	typedEntry(operations.EthNodeGetNodeHealth),
	typedEntry(operations.EthNodeGetPeers),
	typedEntry(operations.EthNodeGetBeaconHeaders),
	typedEntry(operations.EthNodeGetConfigSpec),
	typedEntry(operations.EthNodeGetForkSchedule),
	typedEntry(operations.EthNodeGetDepositContract),
	typedEntry(operations.EthNodeEthSyncing),
	typedEntry(operations.EthNodeEthChainID),
	typedEntry(operations.EthNodeEthGetBlockByNumber),
	typedEntry(operations.EthNodeNetPeerCount),
	typedEntry(operations.EthNodeBeaconGet),
	typedEntry(operations.EthNodeExecutionRPC),
	typedEntry(operations.CBTListNetworks),
	typedEntry(operations.CBTListModels),
	typedEntry(operations.CBTListExternalModels),
	typedEntry(operations.CBTGetExternalModel),
	typedEntry(operations.CBTGetExternalBounds),
	typedEntry(operations.CBTListTransformations),
	typedEntry(operations.CBTGetTransformation),
	typedEntry(operations.CBTGetTransformationCoverage),
	typedEntry(operations.CBTDebugCoverage),
	typedEntry(operations.CBTGetScheduledRuns),
	typedEntry(operations.CBTGetIntervalTypes),
	typedEntry(operations.CBTLinkModel),
	typedEntry(operations.BenchmarkoorGetIndex),
	typedEntry(operations.BenchmarkoorListRuns),
	typedEntry(operations.BenchmarkoorGetRun),
	typedEntry(operations.BenchmarkoorListLiveRuns),
	typedEntry(operations.BenchmarkoorListSuites),
	typedEntry(operations.BenchmarkoorGetSuiteStats),
	typedEntry(operations.BenchmarkoorQueryTestStats),
	typedEntry(operations.BenchmarkoorQueryBlockLogs),
	typedEntry(operations.BenchmarkoorGetFile),
	typedEntry(operations.BenchmarkoorLinkRun),
	typedEntry(operations.BenchmarkoorLinkSuite),
	typedEntry(operations.WorkflowsList),
	typedEntry(operations.WorkflowsRunStatus),
	typedEntry(operations.WorkflowsDispatch),
	typedEntry(operations.EVMFaucetStart),
	typedEntry(operations.EVMFaucetStatus),
	typedEntry(operations.UploadsCreate),
}, devnetServiceOperations())

func catalogOperationByID(id string) (catalogOperation, bool) {
	for _, op := range operationCatalog {
		if op.ID == id {
			return op, true
		}
	}

	return catalogOperation{}, false
}
