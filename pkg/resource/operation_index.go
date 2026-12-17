package resource

import (
	"fmt"
	"sync"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/embedding"
)

type OperationDoc struct {
	ID   string
	Text string
}

type OperationIndex struct {
	embedder embedding.Embedder
	ids      []string
	vectors  [][]float32
}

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

type RefreshableOperationIndex struct {
	mu  sync.RWMutex
	idx *OperationIndex
}

func NewRefreshableOperationIndex(idx *OperationIndex) *RefreshableOperationIndex {
	return &RefreshableOperationIndex{idx: idx}
}

func (r *RefreshableOperationIndex) Similarity(query string) (map[string]float64, error) {
	r.mu.RLock()
	idx := r.idx
	r.mu.RUnlock()

	if idx == nil {
		return nil, fmt.Errorf("operation index not ready")
	}

	return idx.Similarity(query)
}

func (r *RefreshableOperationIndex) Swap(idx *OperationIndex) {
	r.mu.Lock()
	r.idx = idx
	r.mu.Unlock()
}
