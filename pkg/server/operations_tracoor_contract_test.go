package server

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ethpandaops/cartographoor/pkg/discovery"
	tracoorgw "github.com/ethpandaops/tracoor/pkg/api"
	tracoorapi "github.com/ethpandaops/tracoor/pkg/proto/tracoor/api"
	gwruntime "github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/ethpandaops/panda/pkg/operations"
)

const (
	tracoorContractBefore = "2026-06-12T00:00:00Z"
	tracoorContractAfter  = "2026-06-01T00:00:00Z"
)

func TestTracoorListArtifactsMatchesGatewayContract(t *testing.T) {
	t.Parallel()

	for artifact, spec := range tracoorArtifacts {
		t.Run(artifact, func(t *testing.T) {
			t.Parallel()

			fake := &tracoorContractServer{}
			svc := newTracoorContractService(t, fake)

			args := tracoorContractFilterArgs(artifact, spec)
			args["id"] = "11111111-2222-3333-4444-555555555555"
			args["limit"] = 7
			args["offset"] = 3
			args["order_by"] = "fetched_at ASC"

			rec := httptest.NewRecorder()
			handled := serveAsOperator(svc, "tracoor.list_artifacts", rec, newTracoorOpRequest(t, args))

			require.True(t, handled)
			require.Equal(t, http.StatusOK, rec.Code, "gateway rejected panda's request: %s", rec.Body.String())
			require.NotNil(t, fake.last, "the fake Tracoor server never received the request")

			msg := fake.last.ProtoReflect()
			assertTracoorContractFilters(t, msg, spec)
			assert.Equal(t, "11111111-2222-3333-4444-555555555555", tracoorProtoString(t, msg, "id"))

			pagination := tracoorProtoMessage(t, msg, "pagination")
			assert.Equal(t, int64(7), pagination.Get(pagination.Descriptor().Fields().ByName("limit")).Int())
			assert.Equal(t, int64(3), pagination.Get(pagination.Descriptor().Fields().ByName("offset")).Int())
			assert.Equal(t, "fetched_at ASC", pagination.Get(pagination.Descriptor().Fields().ByName("order_by")).String())
		})
	}
}

func TestTracoorCountArtifactsMatchesGatewayContract(t *testing.T) {
	t.Parallel()

	for artifact, spec := range tracoorArtifacts {
		t.Run(artifact, func(t *testing.T) {
			t.Parallel()

			fake := &tracoorContractServer{}
			svc := newTracoorContractService(t, fake)

			rec := httptest.NewRecorder()
			handled := serveAsOperator(svc,
				"tracoor.count_artifacts", rec, newTracoorOpRequest(t, tracoorContractFilterArgs(artifact, spec)))

			require.True(t, handled)
			require.Equal(t, http.StatusOK, rec.Code, "gateway rejected panda's request: %s", rec.Body.String())
			require.NotNil(t, fake.last, "the fake Tracoor server never received the request")

			assertTracoorContractFilters(t, fake.last.ProtoReflect(), spec)
		})
	}
}

func TestTracoorListUniqueValuesMatchesGatewayContract(t *testing.T) {
	t.Parallel()

	for artifact, spec := range tracoorArtifacts {
		t.Run(artifact, func(t *testing.T) {
			t.Parallel()

			fake := &tracoorContractServer{}
			svc := newTracoorContractService(t, fake)

			fields := make([]any, 0, len(spec.uniqueFields))
			for _, field := range spec.uniqueFields {
				fields = append(fields, field)
			}

			rec := httptest.NewRecorder()
			handled := serveAsOperator(svc, "tracoor.list_unique_values", rec, newTracoorOpRequest(t, map[string]any{
				"network":  "testnet",
				"artifact": artifact,
				"fields":   fields,
			}))

			require.True(t, handled)
			require.Equal(t, http.StatusOK, rec.Code, "gateway rejected panda's request: %s", rec.Body.String())
			require.NotNil(t, fake.last, "the fake Tracoor server never received the request")

			msg := fake.last.ProtoReflect()
			fd := msg.Descriptor().Fields().ByName("fields")
			require.NotNil(t, fd)

			received := make([]string, 0, len(spec.uniqueFields))

			list := msg.Get(fd).List()
			for i := 0; i < list.Len(); i++ {
				enumValue := fd.Enum().Values().ByNumber(list.Get(i).Enum())
				require.NotNil(t, enumValue)
				received = append(received, string(enumValue.Name()))
			}

			assert.Equal(t, spec.uniqueFields, received)
		})
	}
}

func TestTracoorGetConfigMatchesGatewayContract(t *testing.T) {
	t.Parallel()

	fake := &tracoorContractServer{}
	svc := newTracoorContractService(t, fake)

	rec := httptest.NewRecorder()
	handled := serveAsOperator(svc, "tracoor.get_config", rec, newTracoorOpRequest(t, map[string]any{
		"network": "testnet",
	}))

	require.True(t, handled)
	require.Equal(t, http.StatusOK, rec.Code, "gateway rejected panda's request: %s", rec.Body.String())
	require.IsType(t, &tracoorapi.GetConfigRequest{}, fake.last)
}

func tracoorContractFilterArgs(artifact string, spec tracoorArtifact) map[string]any {
	args := map[string]any{"network": "testnet", "artifact": artifact}

	for _, key := range spec.stringFilters {
		switch key {
		case "before":
			args[key] = tracoorContractBefore
		case "after":
			args[key] = tracoorContractAfter
		default:
			args[key] = "value-" + key
		}
	}

	for i, key := range spec.numberFilters {
		args[key] = 1000 + i
	}

	return args
}

func assertTracoorContractFilters(t *testing.T, msg protoreflect.Message, spec tracoorArtifact) {
	t.Helper()

	for _, key := range spec.stringFilters {
		switch key {
		case "before", "after":
			expected, err := time.Parse(time.RFC3339, map[string]string{
				"before": tracoorContractBefore,
				"after":  tracoorContractAfter,
			}[key])
			require.NoError(t, err)

			timestamp, ok := tracoorProtoMessage(t, msg, key).Interface().(*timestamppb.Timestamp)
			require.True(t, ok)
			assert.Equal(t, expected.Unix(), timestamp.GetSeconds(), "field %s", key)
		default:
			assert.Equal(t, "value-"+key, tracoorProtoString(t, msg, key), "field %s", key)
		}
	}

	for i, key := range spec.numberFilters {
		fd := msg.Descriptor().Fields().ByName(protoreflect.Name(key))
		require.NotNil(t, fd, "field %s missing from Tracoor request type", key)

		switch fd.Kind() {
		case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind,
			protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
			assert.Equal(t, int64(1000+i), msg.Get(fd).Int(), "field %s", key)
		case protoreflect.MessageKind:
			wrapper := msg.Get(fd).Message()
			value := wrapper.Get(wrapper.Descriptor().Fields().ByName("value"))
			assert.Equal(t, uint64(1000+i), value.Uint(), "field %s", key)
		default:
			assert.Equal(t, uint64(1000+i), msg.Get(fd).Uint(), "field %s", key)
		}
	}
}

func tracoorProtoString(t *testing.T, msg protoreflect.Message, name string) string {
	t.Helper()

	fd := msg.Descriptor().Fields().ByName(protoreflect.Name(name))
	require.NotNil(t, fd, "field %s missing from Tracoor request type", name)

	return msg.Get(fd).String()
}

func tracoorProtoMessage(t *testing.T, msg protoreflect.Message, name string) protoreflect.Message {
	t.Helper()

	fd := msg.Descriptor().Fields().ByName(protoreflect.Name(name))
	require.NotNil(t, fd, "field %s missing from Tracoor request type", name)

	return msg.Get(fd).Message()
}

func newTracoorContractService(t *testing.T, fake tracoorapi.APIServer) *service {
	t.Helper()

	mux := gwruntime.NewServeMux()
	require.NoError(t, tracoorgw.RegisterAPIHandlerServer(context.Background(), mux, fake))

	gateway := httptest.NewServer(mux)
	t.Cleanup(gateway.Close)

	log := logrus.New()
	log.SetOutput(io.Discard)

	return &service{
		log:        log,
		httpClient: gateway.Client(),
		cartographoorClient: tracoorOperationCartographoor{
			networks: map[string]discovery.Network{
				"testnet": {
					Name:        "testnet",
					Status:      "active",
					ServiceURLs: &discovery.ServiceURLs{Tracoor: gateway.URL},
				},
			},
		},
	}
}

type tracoorContractServer struct {
	tracoorapi.UnimplementedAPIServer

	last proto.Message
}

func (s *tracoorContractServer) GetConfig(_ context.Context, req *tracoorapi.GetConfigRequest) (*tracoorapi.GetConfigResponse, error) {
	s.last = req
	return &tracoorapi.GetConfigResponse{}, nil
}

func (s *tracoorContractServer) ListBeaconState(_ context.Context, req *tracoorapi.ListBeaconStateRequest) (*tracoorapi.ListBeaconStateResponse, error) {
	s.last = req
	return &tracoorapi.ListBeaconStateResponse{}, nil
}

func (s *tracoorContractServer) CountBeaconState(_ context.Context, req *tracoorapi.CountBeaconStateRequest) (*tracoorapi.CountBeaconStateResponse, error) {
	s.last = req
	return &tracoorapi.CountBeaconStateResponse{}, nil
}

func (s *tracoorContractServer) ListUniqueBeaconStateValues(_ context.Context, req *tracoorapi.ListUniqueBeaconStateValuesRequest) (*tracoorapi.ListUniqueBeaconStateValuesResponse, error) {
	s.last = req
	return &tracoorapi.ListUniqueBeaconStateValuesResponse{}, nil
}

func (s *tracoorContractServer) ListBeaconBlock(_ context.Context, req *tracoorapi.ListBeaconBlockRequest) (*tracoorapi.ListBeaconBlockResponse, error) {
	s.last = req
	return &tracoorapi.ListBeaconBlockResponse{}, nil
}

func (s *tracoorContractServer) CountBeaconBlock(_ context.Context, req *tracoorapi.CountBeaconBlockRequest) (*tracoorapi.CountBeaconBlockResponse, error) {
	s.last = req
	return &tracoorapi.CountBeaconBlockResponse{}, nil
}

func (s *tracoorContractServer) ListUniqueBeaconBlockValues(_ context.Context, req *tracoorapi.ListUniqueBeaconBlockValuesRequest) (*tracoorapi.ListUniqueBeaconBlockValuesResponse, error) {
	s.last = req
	return &tracoorapi.ListUniqueBeaconBlockValuesResponse{}, nil
}

func (s *tracoorContractServer) ListBeaconBadBlock(_ context.Context, req *tracoorapi.ListBeaconBadBlockRequest) (*tracoorapi.ListBeaconBadBlockResponse, error) {
	s.last = req
	return &tracoorapi.ListBeaconBadBlockResponse{}, nil
}

func (s *tracoorContractServer) CountBeaconBadBlock(_ context.Context, req *tracoorapi.CountBeaconBadBlockRequest) (*tracoorapi.CountBeaconBadBlockResponse, error) {
	s.last = req
	return &tracoorapi.CountBeaconBadBlockResponse{}, nil
}

func (s *tracoorContractServer) ListUniqueBeaconBadBlockValues(_ context.Context, req *tracoorapi.ListUniqueBeaconBadBlockValuesRequest) (*tracoorapi.ListUniqueBeaconBadBlockValuesResponse, error) {
	s.last = req
	return &tracoorapi.ListUniqueBeaconBadBlockValuesResponse{}, nil
}

func (s *tracoorContractServer) ListBeaconBadBlob(_ context.Context, req *tracoorapi.ListBeaconBadBlobRequest) (*tracoorapi.ListBeaconBadBlobResponse, error) {
	s.last = req
	return &tracoorapi.ListBeaconBadBlobResponse{}, nil
}

func (s *tracoorContractServer) CountBeaconBadBlob(_ context.Context, req *tracoorapi.CountBeaconBadBlobRequest) (*tracoorapi.CountBeaconBadBlobResponse, error) {
	s.last = req
	return &tracoorapi.CountBeaconBadBlobResponse{}, nil
}

func (s *tracoorContractServer) ListUniqueBeaconBadBlobValues(_ context.Context, req *tracoorapi.ListUniqueBeaconBadBlobValuesRequest) (*tracoorapi.ListUniqueBeaconBadBlobValuesResponse, error) {
	s.last = req
	return &tracoorapi.ListUniqueBeaconBadBlobValuesResponse{}, nil
}

func (s *tracoorContractServer) ListExecutionBlockTrace(_ context.Context, req *tracoorapi.ListExecutionBlockTraceRequest) (*tracoorapi.ListExecutionBlockTraceResponse, error) {
	s.last = req
	return &tracoorapi.ListExecutionBlockTraceResponse{}, nil
}

func (s *tracoorContractServer) CountExecutionBlockTrace(_ context.Context, req *tracoorapi.CountExecutionBlockTraceRequest) (*tracoorapi.CountExecutionBlockTraceResponse, error) {
	s.last = req
	return &tracoorapi.CountExecutionBlockTraceResponse{}, nil
}

func (s *tracoorContractServer) ListUniqueExecutionBlockTraceValues(_ context.Context, req *tracoorapi.ListUniqueExecutionBlockTraceValuesRequest) (*tracoorapi.ListUniqueExecutionBlockTraceValuesResponse, error) {
	s.last = req
	return &tracoorapi.ListUniqueExecutionBlockTraceValuesResponse{}, nil
}

func (s *tracoorContractServer) ListExecutionBadBlock(_ context.Context, req *tracoorapi.ListExecutionBadBlockRequest) (*tracoorapi.ListExecutionBadBlockResponse, error) {
	s.last = req
	return &tracoorapi.ListExecutionBadBlockResponse{}, nil
}

func (s *tracoorContractServer) CountExecutionBadBlock(_ context.Context, req *tracoorapi.CountExecutionBadBlockRequest) (*tracoorapi.CountExecutionBadBlockResponse, error) {
	s.last = req
	return &tracoorapi.CountExecutionBadBlockResponse{}, nil
}

func (s *tracoorContractServer) ListUniqueExecutionBadBlockValues(_ context.Context, req *tracoorapi.ListUniqueExecutionBadBlockValuesRequest) (*tracoorapi.ListUniqueExecutionBadBlockValuesResponse, error) {
	s.last = req
	return &tracoorapi.ListUniqueExecutionBadBlockValuesResponse{}, nil
}

func TestTracoorOperationsDecodeRecordedTracoorAnswers(t *testing.T) {
	t.Parallel()

	tracoor, _ := recordedUpstream(t, map[string]recordedAnswer{
		"POST /v1/api/get-config":                      {recording: "tracoor_config_mainnet.json"},
		"POST /v1/api/list-beacon-state":               {recording: "tracoor_list_beacon_state_mainnet.json"},
		"POST /v1/api/list-beacon-block":               {recording: "tracoor_list_beacon_block_mainnet.json"},
		"POST /v1/api/list-execution-block-trace":      {recording: "tracoor_list_execution_block_trace_mainnet.json"},
		"POST /v1/api/list-execution-bad-block":        {recording: "tracoor_list_execution_bad_block_mainnet.json"},
		"POST /v1/api/count-beacon-state":              {recording: "tracoor_count_beacon_state_mainnet.json"},
		"POST /v1/api/list-unique-beacon-state-values": {recording: "tracoor_unique_beacon_state_mainnet.json"},
	})
	svc := newTracoorOperationService(tracoor.Client().Transport)
	svc.cartographoorClient = tracoorOperationCartographoor{networks: map[string]discovery.Network{
		"testnet": {ServiceURLs: &discovery.ServiceURLs{Tracoor: tracoor.URL}},
	}}

	assert.Equal(t, operations.TracoorConfig{}, executeTyped[operations.TracoorConfig](t, svc, operations.TracoorGetConfig.ID, map[string]any{"network": "testnet"}),
		"mainnet's Tracoor sets no network config or tools")

	list := func(artifact string) operations.TracoorCaptures {
		return executeTyped[operations.TracoorCaptures](t, svc, operations.TracoorListArtifacts.ID, map[string]any{"network": "testnet", "artifact": artifact, "limit": 2})
	}

	states := list("beacon_state")
	assert.Equal(t, "beacon_state", states.Artifact)
	require.Len(t, states.Captures, 2)
	assert.Equal(t, operations.TracoorCapture{
		ID:                   "808d8d02-4e6b-4803-bd88-139a49e4a56f",
		Node:                 "utility-mainnet-teku-erigon-001",
		FetchedAt:            "2026-12-17T20:36:50.485196Z",
		Network:              "mainnet",
		NodeVersion:          "teku/v26.10.2/linux-x86_64/-eclipseadoptium-openjdk64bitservervm-java-25",
		BeaconImplementation: "teku",
		Slot:                 "15892981",
		Epoch:                "496655",
		StateRoot:            "0x4a89086742d5a262af387ce0e744720cb9fe05ca8140e6283ff900b80139f2a2",
		ContentHash:          ptr("2b190c845a003a6fc5e1b01e31026b2be00901f804592c746eb8c06a76a0194f"),
		VerifiedAt:           ptr("2026-12-17T20:36:55.546844Z"),
		ContentMatchedAt:     ptr("2026-12-17T20:36:55.546844Z"),
		AgreementCount:       ptr(uint32(6)),
	}, states.Captures[0])

	blocks := list("beacon_block")
	assert.Equal(t, "0xfafad7b155e621b54d8bf31bd801788b0015037bac842b2000da2c4cc6e107a6", blocks.Captures[0].BlockRoot)
	assert.Nil(t, blocks.Captures[0].ContentMatchedAt, "a time Tracoor sends as null is left out")

	traces := list("execution_block_trace")
	assert.Equal(t, "26652495", traces.Captures[0].BlockNumber)
	assert.Equal(t, "besu", traces.Captures[0].ExecutionImplementation)

	badBlocks := list("execution_bad_block")
	assert.Equal(t, "Titan (titanbuilder.xyz)", badBlocks.Captures[0].BlockExtraData)

	assert.Equal(t, operations.TracoorCount{Artifact: "beacon_state", Count: 351118},
		executeTyped[operations.TracoorCount](t, svc, operations.TracoorCountArtifacts.ID, map[string]any{"network": "testnet", "artifact": "beacon_state"}))

	assert.Equal(t, operations.TracoorUniqueValues{
		"beacon_implementation": {"grandine", "lighthouse", "lodestar", "nimbus", "prysm", "teku"},
		"slot":                  {},
	}, executeTyped[operations.TracoorUniqueValues](t, svc, operations.TracoorListUniqueValues.ID, map[string]any{
		"network": "testnet", "artifact": "beacon_state", "fields": []any{"beacon_implementation", "slot"},
	}), "only the fields asked for")
}

func TestTracoorOperationsDecodeWhatTracoorsGatewayEncodes(t *testing.T) {
	t.Parallel()

	fetched := time.Date(2026, 6, 11, 0, 0, 0, 0, time.UTC)
	svc := newTracoorContractService(t, &tracoorPopulatedServer{fetched: timestamppb.New(fetched)})

	blobs := executeTyped[operations.TracoorCaptures](t, svc, operations.TracoorListArtifacts.ID, map[string]any{"network": "testnet", "artifact": "beacon_bad_blob"})
	assert.Equal(t, operations.TracoorCaptures{Artifact: "beacon_bad_blob", Captures: []operations.TracoorCapture{{
		ID:                   "11111111-2222-3333-4444-555555555555",
		Node:                 "node-1",
		FetchedAt:            "2026-06-11T00:00:00Z",
		Network:              "testnet",
		NodeVersion:          "Lighthouse/v8",
		BeaconImplementation: "lighthouse",
		Slot:                 "18446744073709551615",
		Epoch:                "7",
		BlockRoot:            "0xab",
		Index:                "3",
		ContentHash:          ptr(""),
	}}}, blobs, "uint64 wrappers arrive as decimal strings and keep all 64 bits")

	badBlocks := executeTyped[operations.TracoorCaptures](t, svc, operations.TracoorListArtifacts.ID, map[string]any{"network": "testnet", "artifact": "beacon_bad_block"})
	assert.Equal(t, []operations.TracoorCapture{}, badBlocks.Captures)

	assert.Equal(t, operations.TracoorCount{Artifact: "beacon_bad_blob"},
		executeTyped[operations.TracoorCount](t, svc, operations.TracoorCountArtifacts.ID, map[string]any{"network": "testnet", "artifact": "beacon_bad_blob"}),
		"an unset count is zero")

	assert.Equal(t, operations.TracoorUniqueValues{"index": {"0", "5"}, "node": {"node-1"}},
		executeTyped[operations.TracoorUniqueValues](t, svc, operations.TracoorListUniqueValues.ID, map[string]any{
			"network": "testnet", "artifact": "beacon_bad_blob", "fields": []any{"node", "index"},
		}))

	assert.Equal(t, operations.TracoorConfig{Config: operations.TracoorInstanceConfig{Ethereum: operations.TracoorEthereumConfig{
		Config: operations.TracoorNetworkConfig{Repository: "ethpandaops/testnet-config", Branch: "main", Path: "network-configs/devnet-0"},
		Tools: operations.TracoorToolsConfig{
			Ncli: operations.TracoorToolRepository{Repository: "status-im/nimbus-eth2", Branch: "stable"},
			Zcli: operations.TracoorZcliConfig{Fork: "fulu"},
		},
	}}}, executeTyped[operations.TracoorConfig](t, svc, operations.TracoorGetConfig.ID, map[string]any{"network": "testnet"}))
}

func TestTracoorOperationsRefuseAnswersMissingAFieldTracoorAlwaysSends(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		id, route, recording string
		args                 map[string]any
		field                []string
	}{
		{operations.TracoorGetConfig.ID, "POST /v1/api/get-config", "tracoor_config_mainnet.json", map[string]any{}, []string{"config", "ethereum"}},
		{operations.TracoorListArtifacts.ID, "POST /v1/api/list-beacon-state", "tracoor_list_beacon_state_mainnet.json", map[string]any{"artifact": "beacon_state"}, []string{"beacon_states"}},
		{operations.TracoorCountArtifacts.ID, "POST /v1/api/count-beacon-state", "tracoor_count_beacon_state_mainnet.json", map[string]any{"artifact": "beacon_state"}, []string{"count"}},
	} {
		tracoor, _ := recordedUpstream(t, map[string]recordedAnswer{tc.route: {body: withoutField(t, tc.recording, tc.field...)}})
		svc := newTracoorOperationService(tracoor.Client().Transport)
		svc.cartographoorClient = tracoorOperationCartographoor{networks: map[string]discovery.Network{
			"testnet": {ServiceURLs: &discovery.ServiceURLs{Tracoor: tracoor.URL}},
		}}

		tc.args["network"] = "testnet"
		_, _, err := executeAsOperator(t, svc, tc.id, tc.args)
		assert.Equal(t, http.StatusBadGateway, resultStatus(operations.Media{}, err), "%s without %v", tc.id, tc.field)
	}

	answer := strings.Replace(string(recorded(t, "tracoor_list_beacon_state_mainnet.json")), `"fetched_at"`, `"fetchedAt"`, 1)

	tracoor, _ := recordedUpstream(t, map[string]recordedAnswer{"POST /v1/api/list-beacon-state": {body: []byte(answer)}})
	svc := newTracoorOperationService(tracoor.Client().Transport)
	svc.cartographoorClient = tracoorOperationCartographoor{networks: map[string]discovery.Network{
		"testnet": {ServiceURLs: &discovery.ServiceURLs{Tracoor: tracoor.URL}},
	}}

	_, _, err := executeAsOperator(t, svc, operations.TracoorListArtifacts.ID, map[string]any{"network": "testnet", "artifact": "beacon_state"})
	assert.Equal(t, http.StatusBadGateway, resultStatus(operations.Media{}, err), "a capture without fetched_at")
}

type tracoorPopulatedServer struct {
	tracoorContractServer

	fetched *timestamppb.Timestamp
}

func (s *tracoorPopulatedServer) ListBeaconBadBlob(context.Context, *tracoorapi.ListBeaconBadBlobRequest) (*tracoorapi.ListBeaconBadBlobResponse, error) {
	return &tracoorapi.ListBeaconBadBlobResponse{BeaconBadBlobs: []*tracoorapi.BeaconBadBlob{{
		Id:                   wrapperspb.String("11111111-2222-3333-4444-555555555555"),
		Node:                 wrapperspb.String("node-1"),
		FetchedAt:            s.fetched,
		Slot:                 wrapperspb.UInt64(math.MaxUint64),
		Epoch:                wrapperspb.UInt64(7),
		BlockRoot:            wrapperspb.String("0xab"),
		NodeVersion:          wrapperspb.String("Lighthouse/v8"),
		Network:              wrapperspb.String("testnet"),
		BeaconImplementation: wrapperspb.String("lighthouse"),
		Index:                wrapperspb.UInt64(3),
		ContentHash:          wrapperspb.String(""),
	}}}, nil
}

func (s *tracoorPopulatedServer) ListUniqueBeaconBadBlobValues(context.Context, *tracoorapi.ListUniqueBeaconBadBlobValuesRequest) (*tracoorapi.ListUniqueBeaconBadBlobValuesResponse, error) {
	return &tracoorapi.ListUniqueBeaconBadBlobValuesResponse{Node: []string{"node-1"}, Index: []uint64{0, 5}, Slot: []uint64{1}}, nil
}

func (s *tracoorPopulatedServer) GetConfig(context.Context, *tracoorapi.GetConfigRequest) (*tracoorapi.GetConfigResponse, error) {
	return &tracoorapi.GetConfigResponse{Config: &tracoorapi.Config{Ethereum: &tracoorapi.EthereumConfig{
		Config: &tracoorapi.EthereumNetworkConfig{Repository: "ethpandaops/testnet-config", Branch: "main", Path: "network-configs/devnet-0"},
		Tools: &tracoorapi.ToolsConfig{
			Ncli: &tracoorapi.GitRepositoryConfig{Repository: "status-im/nimbus-eth2", Branch: "stable"},
			Zcli: &tracoorapi.ZcliConfig{Fork: "fulu"},
		},
	}}}, nil
}

func ptr[T any](value T) *T {
	return &value
}
