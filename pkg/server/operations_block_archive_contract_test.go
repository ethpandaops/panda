package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/operations"
)

const blockArchiveRecordedRoot = "0x29bf974032bd545abbfc0ab0bec1a4eac98ecbd8843a30221f84f9f0274fd5b5"

func recordedBlockArchive(t *testing.T, networks string) (*httptest.Server, *[]string) {
	t.Helper()

	var paths []string

	archive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)

		switch r.URL.Path {
		case "/api/v1/networks":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(networks))
		case "/hoodi/2000000/" + blockArchiveRecordedRoot + ".json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(recorded(t, "block_archive_hoodi_2000000.json"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(archive.Close)

	return archive, &paths
}

func TestBlockArchiveListNetworksDecodesTheRecordedList(t *testing.T) {
	t.Parallel()

	recording := string(recorded(t, "block_archive_networks.json"))
	requireRecordedFieldsKnown(t, []byte(recording), reflect.TypeFor[operations.BlockArchiveNetworks]())

	for name, tc := range map[string]struct {
		args map[string]any
		want []string
	}{
		"all":      {map[string]any{}, []string{"bal-devnet-0", "glamsterdam-devnet-8", "hegota-devnet-0", "hoodi"}},
		"polling":  {map[string]any{"active": true}, []string{"hegota-devnet-0", "hoodi"}},
		"inactive": {map[string]any{"active": false}, []string{"bal-devnet-0", "glamsterdam-devnet-8"}},
	} {
		archive, _ := recordedBlockArchive(t, recording)

		_, data, err := executeAsOperator(t, blockArchiveService(t, archive), operations.BlockArchiveListNetworks.ID, tc.args)
		require.NoError(t, err, name)

		var networks operations.BlockArchiveNetworks
		require.NoError(t, json.Unmarshal(data, &networks), name)

		names := make([]string, 0, len(networks.Networks))
		for _, network := range networks.Networks {
			names = append(names, network.Name)
		}

		assert.Equal(t, tc.want, names, name)

		if name == "all" {
			assert.Equal(t, uint64(7091047534), *networks.Networks[1].ChainID, "a chain id past 2^32 survives")
			assert.Equal(t, "https://tracoor.hegota-devnet-0.ethpandaops.io", *networks.Networks[2].TracoorURL)
			assert.Nil(t, networks.Networks[0].TracoorURL)
			assert.NotContains(t, string(data), `"kind"`, "the result is the list, not an envelope")
		}
	}

	for _, args := range []map[string]any{{}, {"active": true}} {
		archive, _ := recordedBlockArchive(t, `{"networks":[]}`)
		_, data, err := executeAsOperator(t, blockArchiveService(t, archive), operations.BlockArchiveListNetworks.ID, args)
		require.NoError(t, err)
		assert.JSONEq(t, `{"networks":[]}`, string(data), "an empty archive lists no networks, not null")
	}

	archive, _ := recordedBlockArchive(t, `{"networks":[{"name":"hoodi","status":"active"}]}`)
	_, _, err := executeAsOperator(t, blockArchiveService(t, archive), operations.BlockArchiveListNetworks.ID, map[string]any{})
	assert.Equal(t, http.StatusBadGateway, resultStatus(operations.Media{}, err), "a network missing a field the archive always sends is refused")
}

func TestBlockArchiveGetBlockJSONReturnsTheRecordedBlockUnchanged(t *testing.T) {
	t.Parallel()

	archive, paths := recordedBlockArchive(t, `{"networks":[]}`)
	svc := blockArchiveService(t, archive)

	media, data, err := executeAsOperator(t, svc, operations.BlockArchiveGetBlockJSON.ID, map[string]any{
		"network": "hoodi", "slot": 2000000, "block_root": "0x" + strings.ToUpper(blockArchiveRecordedRoot[2:]),
	})
	require.NoError(t, err)
	assert.Equal(t, "application/json", media.ContentType)
	assert.Equal(t, recorded(t, "block_archive_hoodi_2000000.json"), data)

	var block struct {
		Fork  string `json:"fork"`
		Block struct {
			Message struct {
				Slot uint64 `json:"slot"`
			} `json:"message"`
		} `json:"block"`
	}
	require.NoError(t, json.Unmarshal(data, &block))
	assert.Equal(t, "fulu", block.Fork, "the shape of the block is the fork's, so the operation returns Media")
	assert.Equal(t, uint64(2000000), block.Block.Message.Slot)

	*paths = nil

	for _, args := range []map[string]any{
		{"network": "hoodi", "slot": "2000000", "block_root": blockArchiveRecordedRoot},
		{"network": "hoodi/..", "slot": 2000000, "block_root": blockArchiveRecordedRoot},
		{"network": "hoodi", "slot": 2000000, "block_root": "0x1234"},
	} {
		_, _, err := executeAsOperator(t, svc, operations.BlockArchiveGetBlockJSON.ID, args)
		assert.Equal(t, http.StatusBadRequest, resultStatus(operations.Media{}, err), args)
	}

	assert.Empty(t, *paths, "a bad argument never reaches the archive")
}

func TestBlockArchiveLinkNamesTheBlockDownloadSSZFetches(t *testing.T) {
	t.Parallel()

	archive, _ := recordedBlockArchive(t, `{"networks":[]}`)

	_, data, err := executeAsOperator(t, blockArchiveService(t, archive), operations.BlockArchiveLink.ID, map[string]any{
		"network": "hoodi", "slot": 2000000, "block_root": "0x" + strings.ToUpper(blockArchiveRecordedRoot[2:]),
	})
	require.NoError(t, err)

	var link operations.BlockArchiveBlockLink
	require.NoError(t, json.Unmarshal(data, &link))
	assert.Equal(t, archive.URL+"/hoodi/2000000/", link.URL)
	assert.Equal(t, archive.URL+"/hoodi/2000000/"+blockArchiveRecordedRoot+".ssz", link.DownloadURL,
		"the download URL is the path block_archive.download_ssz fetches, with the root in lower case")
}

func TestBlockArchiveRefusesAnswersOverItsLimits(t *testing.T) {
	t.Parallel()

	const listLimit, blockLimit = 1 << 20, 50 << 20

	networks := `{"networks":[]}`

	for _, tc := range []struct {
		name, id string
		size     int
		args     map[string]any
		want     int
	}{
		{"networks at the limit", operations.BlockArchiveListNetworks.ID, listLimit, map[string]any{}, http.StatusOK},
		{"networks over the limit", operations.BlockArchiveListNetworks.ID, listLimit + 1, map[string]any{}, http.StatusBadGateway},
		{"block at the limit", operations.BlockArchiveDownloadSSZ.ID, blockLimit, map[string]any{"network": "hoodi", "slot": 2000000, "block_root": blockArchiveRecordedRoot}, http.StatusOK},
		{"block over the limit", operations.BlockArchiveDownloadSSZ.ID, blockLimit + 1, map[string]any{"network": "hoodi", "slot": 2000000, "block_root": blockArchiveRecordedRoot}, http.StatusBadGateway},
	} {
		archive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/networks" && tc.id == operations.BlockArchiveListNetworks.ID {
				_, _ = w.Write([]byte(strings.Repeat(" ", tc.size-len(networks)) + networks))

				return
			}

			if r.URL.Path == "/api/v1/networks" {
				_, _ = w.Write([]byte(`{"networks":[{"name":"hoodi","polling":true}]}`))

				return
			}

			_, _ = w.Write(make([]byte, tc.size))
		}))

		_, _, err := executeAsOperator(t, blockArchiveService(t, archive), tc.id, tc.args)
		archive.Close()

		assert.Equal(t, tc.want, resultStatus(operations.Media{}, err), "%s: %v", tc.name, err)
	}
}
