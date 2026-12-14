package resource

import (
	"fmt"
	"sync"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/embedding"
)

// OperationDoc is the text an operation is found by.
type OperationDoc struct {
	ID   string
	Text string
}

// OperationIndex scores operations by semantic similarity to a query.
type OperationIndex struct {
	embedder embedding.Embedder
	ids      []string
	vectors  [][]float32
}

// NewOperationIndex embeds every operation's text.
func NewOperationIndex(log logrus.FieldLogger, embedder embedding.Embedder, docs []OperationDoc) (*OperationIndex, error) {
	texts := make([]string, len(docs))
	ids := make([]string, len(docs))

	for i, d := range docs {
		ids[i], texts[i] = d.ID, d.Text
	}

	vectors, err := embedder.EmbedBatch(texts)
	if err != nil {
		return nil, fmt.Errorf("batch embedding operations: %w", err)
	}

	log.WithFields(logrus.Fields{"component": "operation_index", "operations": len(ids)}).Info("Operation index built")

	return &OperationIndex{embedder: embedder, ids: ids, vectors: vectors}, nil
}

// Similarity returns each operation's similarity to query, keyed by ID.
func (idx *OperationIndex) Similarity(query string) (map[string]float64, error) {
	queryVec, err := idx.embedder.Embed(query)
	if err != nil {
		return nil, fmt.Errorf("embedding query: %w", err)
	}

	scores := make(map[string]float64, len(idx.ids))
	for i, id := range idx.ids {
		scores[id] = dotProduct(queryVec, idx.vectors[i])
	}

	return scores, nil
}

// RefreshableOperationIndex wraps an OperationIndex behind an atomic swap.
type RefreshableOperationIndex struct {
	mu  sync.RWMutex
	idx *OperationIndex
}

// NewRefreshableOperationIndex wraps an initial index.
func NewRefreshableOperationIndex(idx *OperationIndex) *RefreshableOperationIndex {
	return &RefreshableOperationIndex{idx: idx}
}

// Similarity delegates to the current index, or reports not-ready while
// swapped out.
func (r *RefreshableOperationIndex) Similarity(query string) (map[string]float64, error) {
	r.mu.RLock()
	idx := r.idx
	r.mu.RUnlock()

	if idx == nil {
		return nil, fmt.Errorf("operation index not ready")
	}

	return idx.Similarity(query)
}

// Swap replaces the current index (nil parks it as not-ready).
func (r *RefreshableOperationIndex) Swap(idx *OperationIndex) {
	r.mu.Lock()
	r.idx = idx
	r.mu.Unlock()
}
