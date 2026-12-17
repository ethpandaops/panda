package devnet

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/modules/devnet/serviceapi"
	"github.com/ethpandaops/panda/pkg/operations"
)

type recordedAnswer struct {
	Source      string          `json:"source"`
	UpstreamBug string          `json:"upstream_bug"`
	Args        json.RawMessage `json:"args"`
	Request     struct {
		Method string              `json:"method"`
		Path   string              `json:"path"`
		Query  map[string][]string `json:"query"`
		Body   json.RawMessage     `json:"body"`
	} `json:"request"`
	Status      int             `json:"status"`
	ContentType string          `json:"content_type"`
	Body        json.RawMessage `json:"body"`
	Text        *string         `json:"text"`
}

func loadRecordedAnswer(t *testing.T, id string) recordedAnswer {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", "recorded", id+".json"))
	require.NoError(t, err, "every generated operation needs a recorded upstream answer")

	var rec recordedAnswer

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	require.NoError(t, decoder.Decode(&rec))
	require.NotEmpty(t, rec.Source)
	require.NotZero(t, rec.Status)
	require.True(t, (rec.Text == nil) != (len(rec.Body) == 0), "a recording holds a JSON body or a text answer")
	require.True(t, rec.ContentType != "" || (rec.Text != nil && *rec.Text == ""), "only an empty answer has no content type")
	require.Equal(t, rec.Status >= http.StatusBadRequest, rec.UpstreamBug != "",
		"a recorded failure names the upstream bug that makes the operation fail, and only a failure does")

	return rec
}

func (rec recordedAnswer) answer() []byte {
	if rec.Text != nil {
		return []byte(*rec.Text)
	}

	return rec.Body
}

func TestEveryGeneratedOperationKeepsItsRecordedAnswer(t *testing.T) {
	t.Parallel()

	for _, op := range Operations() {
		t.Run(op.ID, func(t *testing.T) {
			t.Parallel()

			rec := loadRecordedAnswer(t, op.ID)

			var sent []serviceapi.Request

			binding := op.Bind(func(_ context.Context, _, service string, req serviceapi.Request) (operations.Media, error) {
				assert.Equal(t, op.Service.Name, service)

				sent = append(sent, req)

				if rec.Status >= http.StatusBadRequest {
					return operations.Media{}, operations.NewError(rec.Status, string(rec.answer()))
				}

				return operations.Media{Status: rec.Status, ContentType: rec.ContentType, Body: bytes.NewReader(rec.answer())}, nil
			})

			registry, err := operations.NewRegistry([]operations.Definition{op.Definition}, []operations.Binding{binding})
			require.NoError(t, err)

			media, err := registry.Execute(context.Background(), op.ID, operations.Body(`{"args":`+string(rec.Args)+`}`))

			require.Len(t, sent, 1)
			assert.Equal(t, rec.Request.Method, sent[0].Method)
			assert.Equal(t, rec.Request.Path, sent[0].Path)
			assert.Equal(t, url.Values(rec.Request.Query).Encode(), sent[0].Query.Encode())

			if len(rec.Request.Body) > 0 || len(sent[0].Body) > 0 {
				assert.JSONEq(t, string(rec.Request.Body), string(sent[0].Body))
			}

			if rec.UpstreamBug != "" {
				var failed *operations.Error
				require.ErrorAs(t, err, &failed)
				assert.Equal(t, rec.Status, failed.Status)

				return
			}

			require.NoError(t, err)

			result, err := io.ReadAll(media.Body)
			require.NoError(t, err)

			if rec.Text != nil {
				assert.Equal(t, rec.ContentType, media.ContentType)
				assert.Equal(t, rec.Status, media.Status)
				assert.Equal(t, *rec.Text, string(result))

				return
			}

			assert.JSONEq(t, string(withoutEmpty(t, rec.Body)), string(withoutEmpty(t, result)),
				"every field %s answered survives in the result", op.Service.Name)
		})
	}
}

func withoutEmpty(t *testing.T, data []byte) []byte {
	t.Helper()

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	var value any
	require.NoError(t, decoder.Decode(&value))

	encoded, err := json.Marshal(pruneEmpty(value))
	require.NoError(t, err)

	return encoded
}

func pruneEmpty(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			if item = pruneEmpty(item); item == nil {
				delete(v, key)
			} else {
				v[key] = item
			}
		}

		if len(v) == 0 {
			return nil
		}
	case []any:
		for i, item := range v {
			v[i] = pruneEmpty(item)
		}

		if len(v) == 0 {
			return nil
		}
	}

	return value
}
