package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/cartographoor"
	"github.com/ethpandaops/panda/pkg/consensusspecs"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/resource"
	"github.com/ethpandaops/panda/pkg/serverapi"
	"github.com/ethpandaops/panda/pkg/types"
)

func decodeStrictly[R any](t *testing.T, data []byte) R {
	t.Helper()

	var result R

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	require.NoError(t, decoder.Decode(&result), string(data))

	return result
}

func runAsOperator[R any](t *testing.T, svc *service, id string, args map[string]any) R {
	t.Helper()

	media, data, err := executeAsOperator(t, svc, id, args)
	require.NoError(t, err, id)
	assert.Equal(t, "application/json", media.ContentType, id)

	return decodeStrictly[R](t, data)
}

type proxyAnswers map[string]string

func (a proxyAnswers) RoundTrip(req *http.Request) (*http.Response, error) {
	body, ok := a[req.URL.Path]
	if !ok {
		return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(strings.NewReader("404 page not found"))}, nil
	}

	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func proxyAnswerService(t *testing.T, answers proxyAnswers) *service {
	t.Helper()

	return testRoutingService(t, answers, []proxy.ClientRoute{{
		Name:   "hosted",
		Client: &routingProxyClient{url: "https://hosted.proxy"},
	}})
}

func TestDatasourcesListDecodesTheRecordedProxyListing(t *testing.T) {
	t.Parallel()

	svc := proxyAnswerService(t, proxyAnswers{"/datasources": string(recorded(t, "proxy_datasources.json"))})

	clickhouse := types.DatasourceInfo{
		Type: "clickhouse", Name: "clickhouse-raw", ProxyName: "hosted",
		Description: "Raw ClickHouse cluster with raw Ethereum event data",
		Metadata:    map[string]string{"database": "default"},
		Contents: []types.DatasetBinding{
			{Dataset: "xatu-raw", Params: map[string]string{"database": "default"}, Notes: "Public networks (mainnet, testnets)."},
			{Dataset: "otel-logs", Params: map[string]string{"database": "external"}, Notes: "Devnet/testnet node container logs (tracked networks)."},
		},
	}
	benchmarkoor := types.DatasourceInfo{
		Type: "benchmarkoor", Name: "production", ProxyName: "hosted",
		Description: "ethPandaOps execution-client benchmark results",
		Metadata:    map[string]string{"ui_url": "https://benchmarkoor.core.ethpandaops.io", "url": "https://benchmarkoor-api.core.ethpandaops.io"},
	}

	for typ, want := range map[string][]types.DatasourceInfo{
		"clickhouse":   {clickhouse},
		"benchmarkoor": {benchmarkoor},
		"tracoor":      {},
	} {
		listed := runAsOperator[operations.Datasources](t, svc, operations.DatasourcesList.ID, map[string]any{"type": typ})
		assert.Equal(t, want, listed.Datasources, typ)
	}

	all := runAsOperator[operations.Datasources](t, svc, operations.DatasourcesList.ID, map[string]any{})

	byType := map[string][]string{}
	for _, ds := range all.Datasources {
		byType[ds.Type] = append(byType[ds.Type], ds.Name)
	}

	assert.Equal(t, map[string][]string{
		"clickhouse":   {"clickhouse-raw"},
		"prometheus":   {"platform"},
		"benchmarkoor": {"production"},
		"ethnode":      {"ethnode"},
	}, byType)
}

func recordedCartographoor(t *testing.T) cartographoor.CartographoorClient {
	t.Helper()

	networks := recorded(t, "cartographoor_networks.json")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(networks)
	}))
	t.Cleanup(upstream.Close)

	log := logrus.New()
	log.SetOutput(io.Discard)

	client := cartographoor.NewCartographoorClient(log, cartographoor.CartographoorConfig{URL: upstream.URL})
	require.NoError(t, client.Start(context.Background()))
	t.Cleanup(func() { _ = client.Stop() })

	return client
}

func TestNetworkOperationsDecodeTheRecordedCartographoorInventory(t *testing.T) {
	t.Parallel()

	log := logrus.New()
	log.SetOutput(io.Discard)

	svc := &service{log: log, cartographoorClient: recordedCartographoor(t)}

	devnet8 := operations.NetworkSummary{ID: "glamsterdam-devnet-8", Name: "devnet-8", ChainID: 7091047534, Status: "active", IsDevnet: true, DevnetGroup: "glamsterdam"}
	devnet7 := operations.NetworkSummary{ID: "glamsterdam-devnet-7", Name: "devnet-7", Status: "inactive", IsDevnet: true, DevnetGroup: "glamsterdam"}
	hoodi := operations.NetworkSummary{ID: "hoodi", Name: "hoodi", ChainID: 560048, Status: "active"}
	mainnet := operations.NetworkSummary{ID: "mainnet", Name: "mainnet", ChainID: 1, Status: "active"}

	active := runAsOperator[operations.Networks](t, svc, operations.NetworkList.ID, map[string]any{})
	assert.Equal(t, operations.Networks{
		Networks:           []operations.NetworkSummary{devnet8, hoodi, mainnet},
		Groups:             []string{"glamsterdam"},
		ActiveDevnetGroups: map[string][]string{"glamsterdam": {"glamsterdam-devnet-8"}},
	}, active)

	all := runAsOperator[operations.Networks](t, svc, operations.NetworkList.ID, map[string]any{"active": false, "devnets_only": true})
	assert.Equal(t, []operations.NetworkSummary{devnet7, devnet8}, all.Networks)

	group := runAsOperator[operations.DevnetGroup](t, svc, operations.NetworkGroup.ID, map[string]any{"group": "glamsterdam"})
	assert.Equal(t, operations.DevnetGroup{Group: "glamsterdam", Networks: []operations.NetworkSummary{devnet7, devnet8}}, group)

	network := runAsOperator[operations.Network](t, svc, operations.NetworkGet.ID, map[string]any{"network": "glamsterdam-devnet-8"})
	assert.Equal(t, "glamsterdam", network.DevnetGroup)
	assert.Equal(t, uint64(7091047534), network.ChainID)
	assert.Equal(t, "ethpandaops/glamsterdam-devnets", network.Repository)
	assert.Equal(t, uint64(1786622400), network.GenesisTime)
	assert.Equal(t, operations.NetworkConsensusFork{Epoch: 1536, Timestamp: 1787212224}, network.Forks.Consensus["gloas"])
	assert.Equal(t, []operations.NetworkBlobSchedule{{Epoch: 0, Timestamp: 1786622400, MaxBlobsPerBlock: 21}}, network.BlobSchedule)
	assert.Equal(t, "https://dora.glamsterdam-devnet-8.ethpandaops.io", network.Endpoints["dora"])
	assert.Equal(t, "https://github.com/ethpandaops/glamsterdam-devnets/tree/master/network-configs/devnet-8/metadata", network.Endpoints["devnet_spec"])
	assert.Equal(t, "https://config.glamsterdam-devnet-8.ethpandaops.io/api/v1/nodes/inventory", network.NodeInventoryURL)
	assert.Contains(t, network.Clients, operations.NetworkImage{Name: "lighthouse", Version: "v8.4.0-rc.1"})

	for id, args := range map[string]map[string]any{
		operations.NetworkGet.ID:   {"network": "glamsterdam-devnet-99"},
		operations.NetworkGroup.ID: {"group": "fusaka"},
	} {
		_, _, err := executeAsOperator(t, svc, id, args)
		assert.Equal(t, http.StatusNotFound, resultStatus(operations.Media{}, err), id)
	}
}

func recordedSpecs(t *testing.T) *consensusspecs.Registry {
	t.Helper()

	reg, err := consensusspecs.Load(bytes.NewReader(recorded(t, "consensus_specs_v1.6.1.tar.gz")), "ethereum/consensus-specs", "v1.6.1")
	require.NoError(t, err)

	return reg
}

func TestSpecsOperationsDecodeTheRecordedConsensusSpecsRelease(t *testing.T) {
	t.Parallel()

	log := logrus.New()
	log.SetOutput(io.Discard)

	svc := &service{log: log, specsRegistry: recordedSpecs(t)}

	constant := runAsOperator[types.SpecConstant](t, svc, operations.SpecsGetConstant.ID, map[string]any{"name": "slots_per_epoch"})
	assert.Equal(t, types.SpecConstant{Name: "SLOTS_PER_EPOCH", Value: "32", Fork: "phase0"}, constant)

	constant = runAsOperator[types.SpecConstant](t, svc, operations.SpecsGetConstant.ID, map[string]any{"name": "ELECTRA_FORK_EPOCH"})
	assert.Equal(t, types.SpecConstant{Name: "ELECTRA_FORK_EPOCH", Value: "364032", Fork: "_config"}, constant)

	listed := runAsOperator[operations.SpecConstants](t, svc, operations.SpecsListConstants.ID, map[string]any{"fork": "electra", "prefix": "max_pending"})
	assert.Equal(t, operations.SpecConstants{Count: 2, Constants: []types.SpecConstant{
		{Name: "MAX_PENDING_DEPOSITS_PER_EPOCH", Value: "16", Fork: "electra"},
		{Name: "MAX_PENDING_PARTIALS_PER_WITHDRAWALS_SWEEP", Value: "8", Fork: "electra"},
	}}, listed)

	spec := runAsOperator[types.ConsensusSpec](t, svc, operations.SpecsGetSpec.ID, map[string]any{"fork": "electra", "topic": "beacon-chain"})
	assert.Equal(t, "Electra -- The Beacon Chain", spec.Title)
	assert.Equal(t, "https://github.com/ethereum/consensus-specs/blob/v1.6.1/specs/electra/beacon-chain.md", spec.URL)
	assert.Contains(t, spec.Content, "def process_pending_deposits(state: BeaconState) -> None:")

	_, _, err := executeAsOperator(t, svc, operations.SpecsGetConstant.ID, map[string]any{"name": "NOT_A_CONSTANT"})
	assert.Equal(t, http.StatusNotFound, resultStatus(operations.Media{}, err))
}

func TestTheQueryToolPagesTheRecordedPhase0AndElectraSpecs(t *testing.T) {
	t.Parallel()

	specs := recordedSpecs(t)
	svc := localAgentService(t, &recordingTransport{})
	svc.specsRegistry = specs
	c, _ := connectMCP(t, localMCPHandler(svc))

	for _, fork := range []string{"phase0", "electra"} {
		full, ok := specs.GetSpec(fork, "beacon-chain")
		require.True(t, ok)
		require.Greater(t, len(full.Content), agentResultLimit, "%s is larger than one agent result", fork)

		res, err := c.CallTool(context.Background(), mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "query", Arguments: map[string]any{
			"operation": operations.SpecsGetSpec.ID, "args": map[string]any{"fork": fork, "topic": "beacon-chain"},
		}}})
		require.NoError(t, err)
		require.False(t, res.IsError, fork)

		texts := resultTexts(t, res)
		require.Len(t, texts, 2, fork)
		assert.LessOrEqual(t, len(texts[0]), agentResultLimit, fork)
		assert.Contains(t, texts[1], "Showing the first", fork)

		page := decodeStrictly[types.ConsensusSpec](t, []byte(texts[0]))
		assert.Equal(t, fork, page.Fork)
		assert.Equal(t, full.Title, page.Title)
		assert.NotEmpty(t, page.Content, fork)
		assert.True(t, strings.HasPrefix(full.Content, page.Content), "%s: the page is the start of the spec", fork)
		assert.True(t, strings.HasSuffix(page.Content, "\n"), "%s: the page ends on a whole line", fork)
	}
}

func TestWorkflowOperationsDecodeTheRecordedProxyAnswers(t *testing.T) {
	t.Parallel()

	svc := proxyAnswerService(t, proxyAnswers{
		"/workflows":          string(recorded(t, "proxy_workflows_list.json")),
		"/workflows/dispatch": string(recorded(t, "proxy_workflows_dispatch.json")),
	})

	image := "ethpandaops/panda:master"
	listed := runAsOperator[operations.Workflows](t, svc, operations.WorkflowsList.ID, map[string]any{})
	assert.Equal(t, operations.Workflows{Workflows: []operations.Workflow{{
		ID: "ci", Description: "Run panda's CI on a ref", Repository: "ethpandaops/panda", Workflow: "ci.yml", Ref: "master",
		Inputs: []operations.WorkflowInput{
			{Name: "image", Value: &image, MaxLength: 4096},
			{Name: "mode", Enum: []string{"fast", "full"}, MaxLength: 16},
		},
	}}}, listed)

	dispatched := runAsOperator[operations.WorkflowDispatch](t, svc, operations.WorkflowsDispatch.ID, map[string]any{"workflow": "ci", "inputs": map[string]any{"mode": "fast"}})
	assert.Equal(t, operations.WorkflowDispatch{
		WorkflowURL: "https://github.com/ethpandaops/panda/actions/workflows/ci.yml",
		RunID:       50156567935,
		RunURL:      "https://github.com/ethpandaops/panda/actions/runs/50156567935",
	}, dispatched)

	for recording, want := range map[string]operations.WorkflowRun{
		"proxy_workflows_run_status.json":             {RunID: 50156567935, Status: "completed", Conclusion: "success", HTMLURL: "https://github.com/ethpandaops/panda/actions/runs/50156567935"},
		"proxy_workflows_run_status_in_progress.json": {RunID: 50156376479, Status: "in_progress", HTMLURL: "https://github.com/ethpandaops/panda/actions/runs/50156376479"},
	} {
		svc := proxyAnswerService(t, proxyAnswers{"/workflows/run-status": string(recorded(t, recording))})
		run := runAsOperator[operations.WorkflowRun](t, svc, operations.WorkflowsRunStatus.ID, map[string]any{"workflow": "ci", "run_id": want.RunID})
		assert.Equal(t, want, run, recording)
	}
}

func TestWorkflowsDispatchSaysTheWorkflowRanWhenTheProxyAnswerCannotBeRead(t *testing.T) {
	t.Parallel()

	renamed := strings.Replace(string(recorded(t, "proxy_workflows_dispatch.json")), `"workflow_url"`, `"workflowUrl"`, 1)
	svc := proxyAnswerService(t, proxyAnswers{"/workflows/dispatch": renamed})

	media, _, err := executeAsOperator(t, svc, operations.WorkflowsDispatch.ID, map[string]any{"workflow": "ci"})
	require.NoError(t, err, "the workflow ran, so an answer missing a field is still a result")
	assert.Contains(t, media.Header.Get(operations.NoteHeader), "workflows.dispatch ran, but its answer does not fit its result")

	svc = proxyAnswerService(t, proxyAnswers{"/workflows/dispatch": `"dispatched"`})
	_, _, err = executeAsOperator(t, svc, operations.WorkflowsDispatch.ID, map[string]any{"workflow": "ci"})

	var failed *operations.Error
	require.True(t, errors.As(err, &failed), "%v", err)
	assert.Equal(t, http.StatusBadGateway, failed.Status)
	assert.Contains(t, failed.Error(), "workflows.dispatch ran")
	assert.Contains(t, failed.Error(), "check its runs before dispatching it again")
}

func TestResourceOperationsReadTheRegisteredResources(t *testing.T) {
	t.Parallel()

	log := logrus.New()
	log.SetOutput(io.Discard)

	reg := resource.NewRegistry(log)
	resource.RegisterGettingStartedResources(log, reg)
	resource.RegisterNetworksResources(log, reg, recordedCartographoor(t))

	svc := &service{log: log, resourceRegistry: reg}

	listed := runAsOperator[operations.Resources](t, svc, operations.ResourcesList.ID, map[string]any{})

	uris := make([]string, 0, len(listed.Resources))
	for _, res := range listed.Resources {
		uris = append(uris, res.URI)
	}

	assert.ElementsMatch(t, []string{"panda://getting-started", "networks://active", "networks://all"}, uris)
	assert.Equal(t, []operations.ResourceTemplate{{
		URITemplate: "networks://{name}",
		Name:        "Network or Group Details",
		Description: "Get details for a specific network, including parsed devnet spec links when available, or all networks in a devnet group",
		MIMEType:    "application/json",
	}}, listed.Templates)

	media, data, err := executeAsOperator(t, svc, operations.ResourcesRead.ID, map[string]any{"uri": "panda://getting-started"})
	require.NoError(t, err)
	assert.Equal(t, "text/markdown", media.ContentType)
	assert.Contains(t, string(data), "panda")

	media, data, err = executeAsOperator(t, svc, operations.ResourcesRead.ID, map[string]any{"uri": "networks://hoodi"})
	require.NoError(t, err)
	assert.Equal(t, "application/json", media.ContentType)
	assert.Contains(t, string(data), `"resource_uri": "networks://hoodi"`)
	assert.Contains(t, string(data), `"chainId": 560048`)

	_, _, err = executeAsOperator(t, svc, operations.ResourcesRead.ID, map[string]any{"uri": "panda://getting-started-guide"})

	var failed *operations.Error
	require.True(t, errors.As(err, &failed), "%v", err)
	assert.Equal(t, http.StatusBadRequest, failed.Status)
	assert.Equal(t, "application/json", failed.ContentType)

	refusal := decodeStrictly[serverapi.ReadResourceError](t, failed.Body)
	assert.NotEmpty(t, refusal.Error)
	require.NotEmpty(t, refusal.Candidates)
	assert.Equal(t, "panda://getting-started", refusal.Candidates[0].URI)
}

func TestUploadsCreateAnswersDecodeIntoUpload(t *testing.T) {
	t.Parallel()

	svc := testUploadService()
	testTrustedListener(svc).BaseURL = "https://panda.example.com"

	stored := runAsOperator[operations.Upload](t, svc, operations.UploadsCreate.ID, map[string]any{"name": "notes.md", "content": "# Notes"})
	assert.NotEmpty(t, stored.ID)
	assert.Equal(t, "notes.html", stored.Name)
	assert.Equal(t, "text/html; charset=utf-8", stored.ContentType)
	assert.Equal(t, "/u/"+stored.ID, stored.PreviewPath)
	assert.Equal(t, "https://panda.example.com/u/"+stored.ID, stored.PreviewURL)
	assert.Empty(t, stored.UploadURL)

	link := runAsOperator[operations.Upload](t, svc, operations.UploadsCreate.ID, map[string]any{"name": "logs.tar.gz"})
	assert.Empty(t, link.ID)
	assert.True(t, strings.HasPrefix(link.UploadURL, "https://panda.example.com/upload/"), link.UploadURL)
	assert.Equal(t, http.MethodPut, link.Method)
	assert.Equal(t, uploadLinkMaxBytes, link.MaxBytes)
	require.NotNil(t, link.ExpiresAt)
	assert.Contains(t, link.Next, "curl -sS -T logs.tar.gz UPLOAD_URL")
}
