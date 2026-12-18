package server

import (
	"io"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"

	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/commands"
	"github.com/ethpandaops/panda/pkg/operations"
)

var (
	hintEntries = sync.OnceValue(func() map[string]catalog.Entry {
		entries := map[string]catalog.Entry{}
		for _, e := range commands.Catalog(commands.Declared()).Operations {
			entries[e.ID] = e
		}

		return entries
	})

	renderedAnswers sync.Map
)

func renderEveryHint(t *testing.T, id string, media operations.Media, data []byte) {
	t.Helper()

	answer := catalog.Answer{ContentType: media.ContentType, Header: media.Header, Body: data}

	for _, cmd := range hintEntries()[id].Commands {
		for _, asJSON := range []bool{false, true} {
			if asJSON && !utf8.Valid(data) {
				continue
			}

			err := cmd.Render.Print(answer, catalog.Output{Stdout: io.Discard, Stderr: io.Discard, JSON: asJSON})
			assert.NoError(t, err, "panda %v (json %t) cannot print the recorded answer of %s", cmd.Path, asJSON, id)
		}
	}

	renderedAnswers.Store(id, true)
}
