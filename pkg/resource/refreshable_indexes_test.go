package resource

import "testing"

func TestRefreshableRunbookIndex_ParkedReportsNotReady(t *testing.T) {
	idx := NewRefreshableRunbookIndex(nil)
	if _, err := idx.Search("query", 5); err == nil {
		t.Fatal("expected not-ready error when inner index is nil")
	}

	idx.Swap(nil)

	if _, err := idx.Search("query", 5); err == nil {
		t.Fatal("expected not-ready error after Swap(nil)")
	}
}

func TestRefreshableEIPIndex_ParkedReportsNotReady(t *testing.T) {
	idx := NewRefreshableEIPIndex(nil)
	if _, err := idx.Search("query", 5); err == nil {
		t.Fatal("expected not-ready error when inner index is nil")
	}

	idx.Swap(nil)

	if _, err := idx.Search("query", 5); err == nil {
		t.Fatal("expected not-ready error after Swap(nil)")
	}
}

func TestRefreshableConsensusSpecIndex_ParkedReportsNotReady(t *testing.T) {
	idx := NewRefreshableConsensusSpecIndex(nil)

	if _, err := idx.SearchSpecs("query", 5); err == nil {
		t.Fatal("expected not-ready error for SearchSpecs when parked")
	}

	if got := idx.SearchConstants("query", 5); got != nil {
		t.Fatalf("expected nil constants while parked, got %v", got)
	}
}
