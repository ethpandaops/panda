package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/operations"
)

type devnetRecording struct {
	Args        json.RawMessage `json:"args"`
	Status      int             `json:"status"`
	ContentType string          `json:"content_type"`
	Body        json.RawMessage `json:"body"`
	Text        *string         `json:"text"`
}

func TestDevnetHintsRenderEveryRecordedAnswer(t *testing.T) {
	entries := map[string]catalog.Entry{}
	for _, e := range Catalog(Declared()).Operations {
		entries[e.ID] = e
	}

	for _, op := range devnet.Operations() {
		data, err := os.ReadFile(filepath.Join("..", "..", "modules", "devnet", "testdata", "recorded", op.ID+".json"))
		require.NoError(t, err, op.ID)

		var rec devnetRecording
		require.NoError(t, json.Unmarshal(data, &rec), op.ID)

		if rec.Status >= http.StatusBadRequest {
			continue
		}

		answer := []byte(rec.Body)
		if rec.Text != nil {
			answer = []byte(*rec.Text)
		}

		binding := op.Bind(func(context.Context, string, string, serviceapi.Request) (operations.Media, error) {
			return operations.Media{Status: rec.Status, ContentType: rec.ContentType, Body: bytes.NewReader(answer)}, nil
		})

		registry, err := operations.NewRegistry([]operations.Definition{op.Definition}, []operations.Binding{binding})
		require.NoError(t, err, op.ID)

		media, err := registry.Execute(context.Background(), op.ID, operations.Body(`{"args":`+string(rec.Args)+`}`))
		require.NoError(t, err, op.ID)

		result, err := io.ReadAll(media.Body)
		require.NoError(t, err, op.ID)

		require.NotEmpty(t, entries[op.ID].Commands, "%s has no command", op.ID)

		for _, cmd := range entries[op.ID].Commands {
			for _, asJSON := range []bool{false, true} {
				err := cmd.Render.Print(
					catalog.Answer{ContentType: media.ContentType, Header: media.Header, Body: result},
					catalog.Output{Stdout: io.Discard, Stderr: io.Discard, JSON: asJSON},
				)
				assert.NoError(t, err, "panda %v (json %t) cannot print the recorded answer of %s", cmd.Path, asJSON, op.ID)
			}
		}
	}
}
