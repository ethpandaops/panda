package commands

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/catalog"
)

func TestEveryOperationHasACompleteCatalogEntry(t *testing.T) {
	require.NoError(t, catalog.Check(Catalog(Declared())))
}

func TestEveryPresentationAndSkipNamesADeclaredOperation(t *testing.T) {
	declared := map[string]bool{}
	for _, d := range Declared() {
		declared[d.ID] = true
	}

	for id := range presentations() {
		if !declared[id] {
			t.Errorf("commands are written for %s, which no operation declares", id)
		}
	}

	for id := range skips {
		if !declared[id] {
			t.Errorf("%s is skipped, but no operation declares it", id)
		}
	}
}
