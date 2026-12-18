package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	blockarchive "github.com/ethpandaops/panda/modules/block_archive"
	"github.com/ethpandaops/panda/pkg/faucet"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/types"
)

func recorded(t *testing.T, name string) []byte {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", "contracts", name))
	require.NoError(t, err)

	return data
}

func recordedHeader(t *testing.T, name string) http.Header {
	t.Helper()

	reader := textproto.NewReader(bufio.NewReader(bytes.NewReader(recorded(t, name))))

	_, err := reader.ReadLine()
	require.NoError(t, err)

	header, err := reader.ReadMIMEHeader()
	require.NoError(t, err)

	return http.Header(header)
}

func executeAsOperator(t *testing.T, svc *service, id string, args map[string]any) (operations.Media, []byte, error) {
	t.Helper()

	body, err := json.Marshal(operations.Request{Args: args})
	require.NoError(t, err)

	media, err := svc.execute(operatorContext(), id, body)
	if err != nil {
		return media, nil, err
	}

	data, err := io.ReadAll(media.Body)
	require.NoError(t, err)

	renderEveryHint(t, id, media, data)

	return media, data, nil
}

func TestDoraGetValidatorDecodesRecordedDoraAnswers(t *testing.T) {
	t.Parallel()

	valid := recorded(t, "dora_validator_hoodi_1.json")
	epoch := []byte(`"activationepoch":0,`)
	answers := map[string]struct {
		status int
		body   []byte
	}{
		"/api/v1/validator/1":                             {http.StatusOK, valid},
		"/api/v1/validator/2":                             {http.StatusOK, bytes.Replace(valid, epoch, nil, 1)},
		"/api/v1/validator/3":                             {http.StatusOK, bytes.Replace(valid, epoch, []byte(`"activationepoch":null,`), 1)},
		"/api/v1/validator/99999999":                      {http.StatusOK, recorded(t, "dora_validator_hoodi_unknown_index.json")},
		"/api/v1/validator/0x" + strings.Repeat("ab", 48): {http.StatusBadRequest, recorded(t, "dora_validator_hoodi_unknown_pubkey.json")},
	}

	dora := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		answer := answers[r.URL.Path]
		w.WriteHeader(answer.status)
		_, _ = w.Write(answer.body)
	}))
	t.Cleanup(dora.Close)

	svc := newDoraOperationService(dora.Client(), dora.URL)

	media, data, err := executeAsOperator(t, svc, operations.DoraGetValidator.ID, map[string]any{"network": "testnet", "index_or_pubkey": "1"})
	require.NoError(t, err)
	assert.Equal(t, "application/json", media.ContentType)

	var validator operations.DoraValidator

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	require.NoError(t, decoder.Decode(&validator))

	assert.Equal(t, operations.DoraValidator{
		Index:                      1,
		Pubkey:                     "0x939143908dd85e009588e04044b9b3049ed903cad85f1f900fae294a7cc980d35763dd98adb011654244765894445876",
		Name:                       "ethpandaops",
		Status:                     "active_ongoing",
		Online:                     true,
		Balance:                    2039800834525,
		EffectiveBalance:           2039000000000,
		ExitEpoch:                  math.MaxUint64,
		WithdrawableEpoch:          math.MaxUint64,
		WithdrawalCredentials:      "0x02000000000000000000000026c5f25a969bf63804701db7f16e931d91d17a32",
		ActivationEpoch:            0,
		ActivationEligibilityEpoch: 0,
	}, validator)

	for _, unknown := range []string{"99999999", "0x" + strings.Repeat("ab", 48)} {
		_, _, err := executeAsOperator(t, svc, operations.DoraGetValidator.ID, map[string]any{"network": "testnet", "index_or_pubkey": unknown})
		assert.Equal(t, http.StatusNotFound, resultStatus(operations.Media{}, err), unknown)
	}

	for _, index := range []string{"2", "3"} {
		_, _, err = executeAsOperator(t, svc, operations.DoraGetValidator.ID, map[string]any{"network": "testnet", "index_or_pubkey": index})
		assert.Equal(t, http.StatusBadGateway, resultStatus(operations.Media{}, err), index)
	}
}

func TestClickHouseQueryReturnsTheFormatClickHouseRecorded(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ recording, sql, format string }{
		{"clickhouse_tsv", "SELECT ...", "TabSeparatedWithNames"},
		{"clickhouse_jsoneachrow", "SELECT ... FORMAT JSONEachRow", "JSONEachRow"},
		{"clickhouse_parquet", "SELECT ... FORMAT Parquet", "Parquet"},
	} {
		header := recordedHeader(t, tc.recording+".headers")
		body := recorded(t, tc.recording+".body")

		transport := &recordingTransport{body: string(body), header: header}
		svc := testRoutingService(t, transport, []proxy.ClientRoute{{
			Name:   "hosted",
			Client: &routingProxyClient{url: "https://hosted.proxy", clickhouse: []types.DatasourceInfo{{Name: "xatu"}}},
		}})

		media, data, err := executeAsOperator(t, svc, operations.ClickHouseQuery.ID, map[string]any{"datasource": "xatu", "sql": tc.sql})
		require.NoError(t, err, tc.recording)

		assert.Equal(t, header.Get("Content-Type"), media.ContentType, tc.recording)
		assert.Equal(t, tc.format, media.Header.Get(operations.ClickHouseFormatHeader), tc.recording)
		assert.Equal(t, body, data, "%s: the bytes ClickHouse returned, unchanged", tc.recording)

		query, err := url.ParseQuery(transport.last.URL.RawQuery)
		require.NoError(t, err)
		assert.Equal(t, operations.ClickHouseDefaultFormat, query.Get("default_format"), tc.recording)
	}
}

func TestBlockArchiveDownloadSSZReturnsTheRecordedBlockUnchanged(t *testing.T) {
	t.Parallel()

	block := recorded(t, "block_archive_hoodi_2000000.ssz")
	root := "0x29bf974032bd545abbfc0ab0bec1a4eac98ecbd8843a30221f84f9f0274fd5b5"

	archive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hoodi/2000000/"+root+".ssz" {
			http.NotFound(w, r)

			return
		}

		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(block)
	}))
	t.Cleanup(archive.Close)

	svc := blockArchiveService(t, archive)

	media, data, err := executeAsOperator(t, svc, operations.BlockArchiveDownloadSSZ.ID, map[string]any{
		"network": "hoodi", "slot": 2000000, "block_root": "0x" + strings.ToUpper(root[2:]),
	})
	require.NoError(t, err)

	assert.Equal(t, "application/octet-stream", media.ContentType)
	assert.Equal(t, block, data)
	assert.Equal(t, uint32(100), binary.LittleEndian.Uint32(data[0:4]), "a SignedBeaconBlock's message starts after its offset and 96-byte signature")
	assert.Equal(t, uint64(2000000), binary.LittleEndian.Uint64(data[100:108]), "the message starts with its slot")

	_, _, err = executeAsOperator(t, svc, operations.BlockArchiveDownloadSSZ.ID, map[string]any{"network": "hoodi", "slot": 2000001, "block_root": root})
	assert.Equal(t, http.StatusNotFound, resultStatus(operations.Media{}, err))
}

func blockArchiveService(t *testing.T, archive *httptest.Server) *service {
	t.Helper()

	log := logrus.New()
	log.SetOutput(io.Discard)

	registry := module.NewRegistry(log)
	registry.Add(blockarchive.New())
	require.NoError(t, registry.InitModule("block_archive", []byte("url: "+archive.URL)))

	return &service{log: log, moduleRegistry: registry, httpClient: archive.Client()}
}

func TestFaucetStartAndStatusDecodeTheRecordedReceipt(t *testing.T) {
	t.Parallel()

	receipt := recorded(t, "hoodi_faucet_receipt.json")

	var answer struct {
		Result struct {
			TransactionHash string `json:"transactionHash"`
			To              string `json:"to"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(receipt, &answer))

	transport := &recordingTransport{body: string(receipt), contentType: "application/json"}
	svc := newEthNodeOperationService(t, true, transport)
	svc.cartographoorClient = newNetworkOperationService().cartographoorClient
	svc.credentials = authedService(t).credentials

	submitted := make(chan struct{})
	svc.faucetJobsOnce.Do(func() {
		svc.faucetJobsInst = newFaucetJobs(func(_ context.Context, _, address string, amount *big.Int, update func(faucet.Progress)) error {
			<-submitted
			update(faucet.Progress{Session: "session", Submitted: true, Result: &faucet.Result{
				Session: "session", Target: address, ClaimHash: answer.Result.TransactionHash, AmountWei: amount.String(),
			}})

			return context.DeadlineExceeded
		})
	})
	t.Cleanup(svc.faucetJobsInst.stop)

	claim := map[string]any{
		"network": "fusaka-devnet-3", "address": "0x2fe0a1e67f077401afe701abda74bc2df0b2cdd2", "amount_wei": "1000000000000000000",
	}
	_, data, err := executeAsOperator(t, svc, operations.EVMFaucetStart.ID, claim)
	require.NoError(t, err)

	var started operations.FaucetJob
	require.NoError(t, json.Unmarshal(data, &started))
	assert.NotEmpty(t, started.ID)
	assert.False(t, started.Terminal)
	close(submitted)

	claim["request_id"] = ""
	_, _, err = executeAsOperator(t, svc, operations.EVMFaucetStart.ID, claim)
	assert.Equal(t, http.StatusBadRequest, resultStatus(operations.Media{}, err))

	var status map[string]any

	require.Eventually(t, func() bool {
		_, data, err := executeAsOperator(t, svc, operations.EVMFaucetStatus.ID, map[string]any{"job_id": started.ID})
		require.NoError(t, err)

		status = nil
		require.NoError(t, json.Unmarshal(data, &status))

		return status["terminal"] == true && status["state"] == operations.FaucetJobConfirmed
	}, time.Second, 5*time.Millisecond)

	for _, key := range []string{"started_at", "expires_at"} {
		stamp, _ := status[key].(string)
		_, err := time.Parse(time.RFC3339Nano, stamp)
		require.NoError(t, err, key)
		delete(status, key)
	}

	assert.Equal(t, map[string]any{
		"job_id":       started.ID,
		"network":      "fusaka-devnet-3",
		"address":      "0x2fe0a1e67f077401afe701abda74bc2df0b2cdd2",
		"amount_wei":   "1000000000000000000",
		"state":        "confirmed",
		"session":      "session",
		"claim_hash":   answer.Result.TransactionHash,
		"block_number": float64(0x409300),
		"terminal":     true,
	}, status, "evm.faucet_status returns the job itself, with these fields")
	assert.Equal(t, "/execution/fusaka-devnet-3/lb/", transport.last.URL.Path)
}
