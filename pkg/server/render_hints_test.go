package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/commands"
	"github.com/ethpandaops/panda/pkg/operations"
)

var updateRendered = flag.Bool("update-rendered", false, "rewrite the rendered answers in testdata/rendered")

const renderedDir = "testdata/rendered"

var testServerAddress = regexp.MustCompile(`127\.0\.0\.1:[0-9]+`)

var (
	hintEntries = sync.OnceValue(func() map[string]catalog.Entry {
		entries := map[string]catalog.Entry{}
		for _, e := range commands.Catalog(commands.Declared()).Operations {
			entries[e.ID] = e
		}

		return entries
	})

	renderedAnswers sync.Map
	renderedFiles   sync.Map
)

func TestMain(m *testing.M) {
	code := m.Run()

	if code == 0 && flag.Lookup("test.run").Value.String() == "" && flag.Lookup("test.skip").Value.String() == "" {
		if problems := renderCoverageProblems(); len(problems) > 0 {
			fmt.Fprintln(os.Stderr, "FAIL: render hints\n  "+strings.Join(problems, "\n  "))

			code = 1
		}
	}

	os.Exit(code)
}

func printsThroughATemplate(e catalog.Entry) bool {
	return slices.ContainsFunc(e.Commands, func(c catalog.Command) bool {
		return c.Render.Kind == catalog.RenderTemplate || c.Render.Kind == catalog.RenderTable || c.Render.Notes != ""
	})
}

func renderCoverageProblems() []string {
	var problems []string

	renderedElsewhere := map[string]bool{}
	for _, op := range devnet.Operations() {
		renderedElsewhere[op.ID] = true
	}

	for id, e := range hintEntries() {
		if _, ok := renderedAnswers.Load(id); !ok && printsThroughATemplate(e) && !renderedElsewhere[id] {
			problems = append(problems, id+" prints through a template, but no test renders a recorded answer of it")
		}
	}

	files, _ := filepath.Glob(filepath.Join(renderedDir, "*", "*.txt"))
	for _, file := range files {
		if _, ok := renderedFiles.Load(file); !ok {
			problems = append(problems, file+" belongs to no recorded answer; delete it or run go test -update-rendered")
		}
	}

	slices.Sort(problems)

	return problems
}

func renderEveryHint(t *testing.T, id string, media operations.Media, data []byte) {
	t.Helper()

	answer := catalog.Answer{ContentType: media.ContentType, Header: media.Header, Body: data}

	var human bytes.Buffer

	for _, cmd := range hintEntries()[id].Commands {
		for _, asJSON := range []bool{false, true} {
			if asJSON && !utf8.Valid(data) {
				continue
			}

			var stdout, stderr bytes.Buffer

			err := cmd.Render.Print(answer, catalog.Output{Stdout: &stdout, Stderr: &stderr, JSON: asJSON})
			assert.NoError(t, err, "panda %v (json %t) cannot print the recorded answer of %s", cmd.Path, asJSON, id)

			if !asJSON && cmd.Render.Kind != catalog.RenderJSON && cmd.Render.Kind != catalog.RenderMedia {
				fmt.Fprintf(&human, "$ panda %s\n%s", strings.Join(cmd.Path, " "), stdout.String())

				if stderr.Len() > 0 {
					fmt.Fprintf(&human, "[stderr]\n%s", stderr.String())
				}
			}
		}
	}

	renderedAnswers.Store(id, true)

	if human.Len() > 0 {
		compareRendered(t, id, answer, human.Bytes())
	}
}

func compareRendered(t *testing.T, id string, answer catalog.Answer, got []byte) {
	t.Helper()

	got = testServerAddress.ReplaceAll(got, []byte("127.0.0.1:PORT"))
	sum := sha256.Sum256(append([]byte(answer.ContentType+"\n"), testServerAddress.ReplaceAll(answer.Body, []byte("127.0.0.1:PORT"))...))
	file := filepath.Join(renderedDir, id, hex.EncodeToString(sum[:6])+".txt")

	if _, seen := renderedFiles.LoadOrStore(file, true); seen {
		return
	}

	if *updateRendered {
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, got, 0o600))

		return
	}

	want, err := os.ReadFile(file)
	require.NoError(t, err, "%s has no rendered output for this answer; run go test ./pkg/server -update-rendered and review it", id)
	assert.Equal(t, string(want), string(got), "panda prints %s's recorded answer differently from %s; run go test ./pkg/server -update-rendered if that is intended", id, file)
}

func renderRecorded(t *testing.T, id string, rec *httptest.ResponseRecorder) {
	t.Helper()

	renderEveryHint(t, id, operations.Media{ContentType: rec.Header().Get("Content-Type"), Header: rec.Header()}, rec.Body.Bytes())
}
