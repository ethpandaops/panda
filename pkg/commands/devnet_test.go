package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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

var updateRendered = flag.Bool("update-rendered", false, "rewrite the rendered answers in testdata/rendered")

func readDevnetRecording(t *testing.T, path string) (devnetRecording, bool) {
	t.Helper()

	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return devnetRecording{}, false
	}

	require.NoError(t, err, path)

	var rec devnetRecording
	require.NoError(t, json.Unmarshal(data, &rec), path)

	return rec, rec.Status < http.StatusBadRequest
}

func TestDevnetHintsRenderEveryRecordedAnswer(t *testing.T) {
	entries := map[string]catalog.Entry{}
	for _, e := range Catalog(Declared()).Operations {
		entries[e.ID] = e
	}

	rendered := map[string]bool{}

	for _, op := range devnet.Operations() {
		var answers []devnetRecording

		for _, path := range []string{
			filepath.Join("..", "..", "modules", "devnet", "testdata", "recorded", op.ID+".json"),
			filepath.Join("testdata", "answers", op.ID+".json"),
		} {
			if rec, ok := readDevnetRecording(t, path); ok {
				answers = append(answers, rec)
			}
		}

		if op.Spec.Table != nil && len(answers) == 0 {
			t.Errorf("%s prints a table, but it has no successful answer to render; add one to testdata/answers", op.ID)
		}

		require.NotEmpty(t, entries[op.ID].Commands, "%s has no command", op.ID)

		var human bytes.Buffer

		for _, rec := range answers {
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

			for _, cmd := range entries[op.ID].Commands {
				for _, asJSON := range []bool{false, true} {
					var stdout bytes.Buffer

					err := cmd.Render.Print(
						catalog.Answer{ContentType: media.ContentType, Header: media.Header, Body: result},
						catalog.Output{Stdout: &stdout, Stderr: io.Discard, JSON: asJSON},
					)
					assert.NoError(t, err, "panda %v (json %t) cannot print the recorded answer of %s", cmd.Path, asJSON, op.ID)

					if !asJSON && cmd.Render.Kind == catalog.RenderTable {
						fmt.Fprintf(&human, "$ panda %s\n%s", strings.Join(cmd.Path, " "), stdout.String())
					}
				}
			}
		}

		if human.Len() > 0 {
			rendered[op.ID+".txt"] = true
			compareRendered(t, op.ID, human.Bytes())
		}
	}

	files, err := os.ReadDir(filepath.Join("testdata", "rendered"))
	require.NoError(t, err)

	for _, f := range files {
		assert.True(t, rendered[f.Name()], "testdata/rendered/%s belongs to no operation with a table; delete it", f.Name())
	}
}

func compareRendered(t *testing.T, id string, got []byte) {
	t.Helper()

	file := filepath.Join("testdata", "rendered", id+".txt")

	if *updateRendered {
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, got, 0o600))

		return
	}

	want, err := os.ReadFile(file)
	require.NoError(t, err, "%s has no rendered output; run go test ./pkg/commands -update-rendered and review it", id)
	assert.Equal(t, string(want), string(got), "panda prints %s's recorded answers differently from %s; run go test ./pkg/commands -update-rendered if that is intended", id, file)
}
