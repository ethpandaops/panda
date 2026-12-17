package resource

import (
	"fmt"
	"sync"
)

type RefreshableExampleIndex struct {
	mu  sync.RWMutex
	idx *ExampleIndex
}

func NewRefreshableExampleIndex(idx *ExampleIndex) *RefreshableExampleIndex {
	return &RefreshableExampleIndex{idx: idx}
}

func (r *RefreshableExampleIndex) Search(query string, limit int) ([]SearchResult, error) {
	r.mu.RLock()
	idx := r.idx
	r.mu.RUnlock()

	if idx == nil {
		return nil, fmt.Errorf("example index not ready")
	}

	return idx.Search(query, limit)
}

func (r *RefreshableExampleIndex) Swap(idx *ExampleIndex) {
	r.mu.Lock()
	r.idx = idx
	r.mu.Unlock()
}
