package resource

import (
	"fmt"
	"sync"
)

type RefreshableRunbookIndex struct {
	mu  sync.RWMutex
	idx *RunbookIndex
}

func NewRefreshableRunbookIndex(idx *RunbookIndex) *RefreshableRunbookIndex {
	return &RefreshableRunbookIndex{idx: idx}
}

func (r *RefreshableRunbookIndex) Search(query string, limit int) ([]RunbookSearchResult, error) {
	r.mu.RLock()
	idx := r.idx
	r.mu.RUnlock()

	if idx == nil {
		return nil, fmt.Errorf("runbook index not ready")
	}

	return idx.Search(query, limit)
}

func (r *RefreshableRunbookIndex) Swap(idx *RunbookIndex) {
	r.mu.Lock()
	r.idx = idx
	r.mu.Unlock()
}

type RefreshableEIPIndex struct {
	mu  sync.RWMutex
	idx *EIPIndex
}

func NewRefreshableEIPIndex(idx *EIPIndex) *RefreshableEIPIndex {
	return &RefreshableEIPIndex{idx: idx}
}

func (r *RefreshableEIPIndex) Search(query string, limit int) ([]EIPSearchResult, error) {
	r.mu.RLock()
	idx := r.idx
	r.mu.RUnlock()

	if idx == nil {
		return nil, fmt.Errorf("EIP index not ready")
	}

	return idx.Search(query, limit)
}

func (r *RefreshableEIPIndex) Swap(idx *EIPIndex) {
	r.mu.Lock()
	r.idx = idx
	r.mu.Unlock()
}

type RefreshableConsensusSpecIndex struct {
	mu  sync.RWMutex
	idx *ConsensusSpecIndex
}

func NewRefreshableConsensusSpecIndex(idx *ConsensusSpecIndex) *RefreshableConsensusSpecIndex {
	return &RefreshableConsensusSpecIndex{idx: idx}
}

// SearchSpecs delegates to the current index, or reports not-ready while swapped
// out (spec search is vector-based and must not mix model spaces).
func (r *RefreshableConsensusSpecIndex) SearchSpecs(query string, limit int) ([]ConsensusSpecSearchResult, error) {
	r.mu.RLock()
	idx := r.idx
	r.mu.RUnlock()

	if idx == nil {
		return nil, fmt.Errorf("consensus spec index not ready")
	}

	return idx.SearchSpecs(query, limit)
}

// SearchConstants delegates to the current index. Constant search is lexical (no
// embedding), so it returns nil — not an error — while the index is swapped out.
func (r *RefreshableConsensusSpecIndex) SearchConstants(query string, limit int) []ConstantSearchResult {
	r.mu.RLock()
	idx := r.idx
	r.mu.RUnlock()

	if idx == nil {
		return nil
	}

	return idx.SearchConstants(query, limit)
}

func (r *RefreshableConsensusSpecIndex) Swap(idx *ConsensusSpecIndex) {
	r.mu.Lock()
	r.idx = idx
	r.mu.Unlock()
}
