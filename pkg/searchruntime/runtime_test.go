package searchruntime

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeEmbedder struct {
	closeErr error
}

func (f *fakeEmbedder) Embed(_ string) ([]float32, error) {
	return []float32{1, 0, 0}, nil
}

func (f *fakeEmbedder) EmbedBatch(texts []string) ([][]float32, error) {
	return f.EmbedQueryBatch(texts)
}

func (f *fakeEmbedder) EmbedQueryBatch(texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0, 0}
	}

	return out, nil
}

func (f *fakeEmbedder) Close() error {
	return f.closeErr
}

func TestRuntimeCloseNil(t *testing.T) {
	t.Parallel()

	var r *Runtime
	assert.NoError(t, r.Close())
}

func TestRuntimeCloseEmpty(t *testing.T) {
	t.Parallel()

	r := &Runtime{}
	assert.NoError(t, r.Close())
}

func TestRuntimeCloseEmbedderError(t *testing.T) {
	t.Parallel()

	embedder := &fakeEmbedder{closeErr: fmt.Errorf("close failed")}
	r := &Runtime{embedder: embedder}

	require.Error(t, r.Close())
}
