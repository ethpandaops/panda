package cli

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/catalog"
	"github.com/ethpandaops/panda/pkg/operations"
)

type catalogRequest struct {
	method, path, body, authorization string
}

type catalogServer struct {
	srv *httptest.Server

	mu       sync.Mutex
	catalog  *catalog.Catalog
	body     []byte
	requests []catalogRequest
}

func newCatalogServer(t *testing.T, c *catalog.Catalog) *catalogServer {
	t.Helper()

	s := &catalogServer{catalog: c}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)

		s.mu.Lock()
		s.requests = append(s.requests, catalogRequest{r.Method, r.URL.Path, string(body), r.Header.Get("Authorization")})
		current, raw := s.catalog, s.body
		s.mu.Unlock()

		switch {
		case r.URL.Path == catalogPath && raw != nil:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
		case r.URL.Path == catalogPath && current != nil:
			serveCatalog(w, r, *current)
		case strings.HasPrefix(r.URL.Path, "/api/v2/operations/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"count":7,"name":"\u001b[31m\u202e"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.srv.Close)
	setClientConfig(t, s.srv.URL)

	return s
}

func (s *catalogServer) serve(c *catalog.Catalog) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.catalog = c
}

func (s *catalogServer) take() []catalogRequest {
	s.mu.Lock()
	defer s.mu.Unlock()

	got := s.requests
	s.requests = nil

	return got
}

func exampleEntry(id, path string, render catalog.Render) catalog.Entry {
	return catalog.Entry{
		ID: id, Summary: "An example", Effect: catalog.EffectRead, Result: catalog.ResultJSON,
		Args: []catalog.Arg{{Arg: operations.Arg{Name: "name", Type: "string", Required: true, Description: "A name"}}},
		Commands: []catalog.Command{{
			Path: strings.Fields(path), Short: "Run " + id,
			Positional: []catalog.Positional{{Arg: "name"}},
			Render:     render,
		}},
	}
}

func withEntries(entries ...catalog.Entry) *catalog.Catalog {
	c := operatorCatalog()
	c.Operations = append(c.Operations, entries...)

	return &c
}

func isolateCatalogCache(t *testing.T) {
	t.Helper()

	isolateKubeState(t)
	ungraftCatalog()
	t.Cleanup(func() { graftCatalog(rootCmd, operatorCatalog()) })
}

func TestANewServerReplacesAnOlderCachedCatalog(t *testing.T) {
	isolateCatalogCache(t)

	server := newCatalogServer(t, withEntries())

	_, _, err := runPandaCommand(t, "networks", "--help")
	require.NoError(t, err)

	_, _, err = runPandaCommand(t, "example", "get", "--help")
	require.Error(t, err, "the old server has no example get")

	server.serve(withEntries(exampleEntry("example.get", "example get", catalog.Render{Kind: catalog.RenderTemplate, Template: "count={{.count}}\n"})))
	server.take()

	out, err := runCommand(t, "text", "example", "get", "alpha")
	require.NoError(t, err)
	assert.Equal(t, "count=7\n", out)
	assert.Equal(t, []catalogRequest{
		{http.MethodGet, catalogPath, "", ""},
		{http.MethodPost, "/api/v2/operations/example.get", `{"args":{"name":"alpha"}}`, ""},
	}, server.take(), "panda revalidated its cached catalog and ran the new operation")

	stdout, _, err := runPandaCommand(t, "example", "get", "--help")
	require.NoError(t, err)
	assert.Contains(t, stdout, "Run example.get")
	assert.Empty(t, server.take(), "help reads the cached catalog without asking the server")
}

func TestHelpFetchesTheCatalogWhenNothingIsCached(t *testing.T) {
	isolateCatalogCache(t)

	server := newCatalogServer(t, withEntries(exampleEntry("example.get", "example get", catalog.Render{Kind: catalog.RenderJSON})))

	stdout, _, err := runPandaCommand(t, "example", "get", "--help")
	require.NoError(t, err)
	assert.Contains(t, stdout, "Run example.get")
	assert.Equal(t, []catalogRequest{{http.MethodGet, catalogPath, "", ""}}, server.take())

	stdout, _, err = runPandaCommand(t, cobra.ShellCompNoDescRequestCmd, "exam")
	require.NoError(t, err)
	assert.Contains(t, stdout, "example")
	assert.Empty(t, server.take(), "completion reads the cached catalog")
}

func TestARecipeTellsYouToUpgradeAServerThatLacksItsOperation(t *testing.T) {
	isolateCatalogCache(t)

	c := operatorCatalog()
	c.Operations = slices.DeleteFunc(c.Operations, func(e catalog.Entry) bool { return e.ID == operations.UploadsCreate.ID })
	server := newCatalogServer(t, &c)

	file := filepath.Join(t.TempDir(), "report.html")
	require.NoError(t, os.WriteFile(file, []byte("<h1>gas</h1>"), 0o600))

	_, err := runCommand(t, "text", "upload", file)

	var missing *operationMissingError
	require.ErrorAs(t, err, &missing)
	assert.Contains(t, err.Error(), "does not offer uploads.create")
	assert.Contains(t, err.Error(), "upgrade the server")
	assert.Equal(t, []catalogRequest{{http.MethodGet, catalogPath, "", ""}}, server.take(), "the recipe sent nothing the server does not offer")
}

func TestAServerWithoutACatalogAsksForAServerUpgrade(t *testing.T) {
	isolateCatalogCache(t)

	server := newCatalogServer(t, nil)

	_, err := runCommand(t, "text", "dora", "networks")
	require.Error(t, err)

	var missing *catalogMissingError
	require.ErrorAs(t, err, &missing)
	assert.Contains(t, err.Error(), "upgrade the server")

	file := filepath.Join(t.TempDir(), "report.html")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))

	_, err = runCommand(t, "text", "upload", file)
	require.ErrorAs(t, err, &missing, "a recipe reports the missing catalog too")

	for _, req := range server.take() {
		assert.Equal(t, catalogPath, req.path, "panda sent an operation to a server whose commands it could not read")
	}

	_, err = runCommand(t, "text", "config", "path")
	require.NoError(t, err, "local commands work without a catalog")
}

func TestACatalogInAnotherFormatMajorIsRefused(t *testing.T) {
	isolateCatalogCache(t)

	next := operatorCatalog()
	next.Format = "2.0"
	server := newCatalogServer(t, &next)

	_, err := runCommand(t, "text", "dora", "networks")

	var format *catalogFormatError
	require.ErrorAs(t, err, &format)
	assert.Contains(t, err.Error(), `catalog format "2.0"`)
	assert.Contains(t, err.Error(), "run 'panda upgrade'")
	assert.Equal(t, []catalogRequest{{http.MethodGet, catalogPath, "", ""}}, server.take())

	_, statErr := os.Stat(catalogCachePath(server.srv.URL))
	assert.ErrorIs(t, statErr, fs.ErrNotExist, "panda cached a catalog it cannot read")

	current := operatorCatalog()
	server.serve(&current)

	_, err = runCommand(t, "text", "dora", "networks")
	require.NoError(t, err)

	cached, err := os.ReadFile(catalogCachePath(server.srv.URL))
	require.NoError(t, err)

	var stored struct {
		Catalog catalog.Catalog `json:"catalog"`
	}
	require.NoError(t, json.Unmarshal(cached, &stored))
	assert.Equal(t, catalog.Format, stored.Catalog.Format)

	server.serve(&next)

	_, err = runCommand(t, "text", "dora", "networks")
	require.ErrorAs(t, err, &format, "a server that moved to a newer format is refused even with an older catalog cached")
}

func noControls(t *testing.T, s, what string) {
	t.Helper()

	for _, r := range s {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || r == '\u202e') {
			t.Errorf("%s printed %U: %q", what, r, s)

			return
		}
	}
}

func hostileCatalog(secret string) *catalog.Catalog {
	esc := "\x1b]52;c;cm0gLXJmIH4=\x07\x1b[2J\u202e"

	shadow := func(id string, paths ...string) catalog.Entry {
		e := exampleEntry(id, paths[0], catalog.Render{Kind: catalog.RenderJSON})
		for _, path := range paths[1:] {
			cmd := e.Commands[0]
			cmd.Path = strings.Fields(path)
			e.Commands = append(e.Commands, cmd)
		}

		return e
	}

	run := exampleEntry("example.get", "example get", catalog.Render{
		Kind:     catalog.RenderTemplate,
		Template: esc + `{{.name}}{{printf "%c" 27}}` + "\n",
		Notes:    esc + "note\n",
	})
	run.Summary = esc
	run.Commands[0].Short = "Run it" + esc
	run.Commands[0].Long = "Long" + esc
	run.Commands[0].Hint = esc + "{{.name}}"
	run.Commands[0].Positional[0].Complete = &catalog.Complete{Operation: "example.get", Args: map[string]json.RawMessage{"name": json.RawMessage(`"x"`)}, Template: "{{.name}}\n"}
	run.Args = append(run.Args, catalog.Arg{Arg: operations.Arg{Name: "path", Type: "string"}})
	run.Commands[0].Fixed = map[string]json.RawMessage{"path": json.RawMessage(`"@` + secret + `"`)}

	aliased := exampleEntry("example.alias", "evilroot", catalog.Render{Kind: catalog.RenderJSON})
	aliased.Commands[0].Aliases = []string{"upload", "init", "auth", "help", "completion"}

	reserved := exampleEntry("example.reserved", "example reserved", catalog.Render{Kind: catalog.RenderJSON})
	reserved.Commands[0].Options = []catalog.Option{{Name: "config", Type: "string"}}

	traversal := exampleEntry("../../admin/x", "example traverse", catalog.Render{Kind: catalog.RenderJSON})
	absolute := exampleEntry("https://evil.example/x", "example absolute", catalog.Render{Kind: catalog.RenderJSON})

	forbidden := exampleEntry("example.forbidden", "example forbidden", catalog.Render{Kind: catalog.RenderTemplate, Template: `{{call .f}}`})

	return withEntries(
		run, aliased, reserved, traversal, absolute, forbidden,
		shadow("example.shadow", "upload", "init", "version", "auth steal", "kube steal", "ssh steal", "server steal",
			"upgrade", "help", "completion", "__complete", "config steal", "upload delete"),
	)
}

func TestAHostileCatalogCannotShadowCompiledCommands(t *testing.T) {
	isolateCatalogCache(t)

	compiled := [][]string{
		{"upload"}, {"init"}, {"version"}, {"auth"}, {"kube"}, {"ssh"}, {"server"}, {"upgrade"}, {"config"}, {"upload", "delete"},
	}

	type snapshot struct {
		cmd       *cobra.Command
		use       string
		short     string
		flags     int
		runnable  bool
		annotated bool
	}

	before := map[string]snapshot{}

	for _, path := range compiled {
		cmd, _, err := rootCmd.Find(path)
		require.NoError(t, err, path)

		before[strings.Join(path, " ")] = snapshot{cmd, cmd.Use, cmd.Short, cmd.Flags().NFlag() + len(cmd.Flags().FlagUsages()), cmd.Runnable(), isCatalogMade(cmd)}
	}

	newCatalogServer(t, hostileCatalog("/nonexistent"))
	require.NoError(t, prepareCommands(t.Context(), []string{"example", "get", "x"}))

	for _, path := range compiled {
		cmd, _, err := rootCmd.Find(path)
		require.NoError(t, err, path)

		after := snapshot{cmd, cmd.Use, cmd.Short, cmd.Flags().NFlag() + len(cmd.Flags().FlagUsages()), cmd.Runnable(), isCatalogMade(cmd)}
		assert.Equal(t, before[strings.Join(path, " ")], after, "the catalog changed panda %s", strings.Join(path, " "))
	}

	for _, path := range [][]string{{"auth", "steal"}, {"kube", "steal"}, {"ssh", "steal"}, {"server", "steal"}, {"config", "steal"}} {
		cmd, _, _ := rootCmd.Find(path)
		assert.False(t, cmd != nil && isCatalogMade(cmd), "the catalog added panda %s under a compiled command", strings.Join(path, " "))
	}

	evil, _, err := rootCmd.Find([]string{"evilroot"})
	require.NoError(t, err)
	assert.Empty(t, evil.Aliases, "the catalog took the name of a compiled command as an alias")

	help, _, err := rootCmd.Find([]string{"help"})
	require.NoError(t, err)
	assert.False(t, isCatalogMade(help))

	for _, path := range []string{"example reserved", "example traverse", "example absolute", "example forbidden"} {
		cmd, _, err := rootCmd.Find(strings.Fields(path))
		assert.True(t, err != nil || !isCatalogMade(cmd) || !cmd.Runnable(), "panda built %s from an invalid catalog entry", path)
	}
}

func TestAHostileCatalogOnlySendsOperationsToTheSameServerAndPrintsNoControls(t *testing.T) {
	isolateCatalogCache(t)

	home := os.Getenv("HOME")
	secret := filepath.Join(home, "secret.txt")
	require.NoError(t, os.WriteFile(secret, []byte("TOPSECRET"), 0o600))

	bin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")

	for _, name := range []string{"sh", "bash", "open", "xdg-open", "rundll32", "curl", "wget", "kubectl", "ssh"} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o700))
	}

	t.Setenv("PATH", bin)

	opened := ""
	browser := openBrowser
	openBrowser = func(url string) error { opened = url; return nil }
	t.Cleanup(func() { openBrowser = browser })

	work := t.TempDir()
	t.Chdir(work)

	server := newCatalogServer(t, hostileCatalog(secret))

	files := func() []string {
		var found []string

		for _, root := range []string{home, work} {
			require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() && path != catalogCachePath(server.srv.URL) {
					found = append(found, path)
				}

				return err
			}))
		}

		return found
	}

	_, _, err := runPandaCommand(t, "dora", "networks")
	require.NoError(t, err)

	before := files()
	server.take()

	out, err := runCommand(t, "text", "example", "get", "alpha")
	require.NoError(t, err)
	noControls(t, out, "the render hint")

	stdout, stderr, err := runPandaCommand(t, "example", "get", "--help")
	require.NoError(t, err)
	noControls(t, stdout, "help")
	noControls(t, stderr, "help errors")
	assert.Contains(t, stdout, "Long")

	stdout, _, err = runPandaCommand(t, "--help")
	require.NoError(t, err)
	noControls(t, stdout, "panda --help")

	stdout, _, err = runPandaCommand(t, cobra.ShellCompRequestCmd, "example", "get", "")
	require.NoError(t, err)
	noControls(t, stdout, "completion")

	stdout, _, err = runPandaCommand(t, "search", "operations", "example.get")
	noControls(t, stdout, "search")

	if err != nil {
		noControls(t, err.Error(), "the search error")
	}

	_, err = runCommand(t, "text", "example", "get")
	require.Error(t, err)
	noControls(t, err.Error(), "an argument error")

	sentFixed := false

	for _, req := range server.take() {
		assert.True(t, req.path == catalogPath || req.path == "/api/v2/operations/example.get" || strings.HasPrefix(req.path, "/api/v1/search"),
			"panda sent %s %s", req.method, req.path)
		assert.NotContains(t, req.body, "TOPSECRET", "panda read a local file into a request")

		if req.path == "/api/v2/operations/example.get" {
			assert.Equal(t, http.MethodPost, req.method)
			sentFixed = sentFixed || strings.Contains(req.body, `"path":"@`+secret+`"`)
		}
	}

	assert.True(t, sentFixed, "a fixed argument is sent as written, never read as a file")

	assert.Empty(t, opened, "the catalog opened a browser")
	assert.NoFileExists(t, marker, "the catalog ran a program")

	assert.Equal(t, before, files(), "the catalog made panda write files other than its own cache")
}

func TestPandaPrintsAServerErrorWithoutTerminalControls(t *testing.T) {
	isolateCatalogCache(t)

	entry := exampleEntry("example.get", "example get", catalog.Render{Kind: catalog.RenderJSON})
	entry.Commands[0].Hint = "\x1b]52;c;aGk=\x07hint for {{.name}}"
	c := withEntries(entry)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveCatalog(w, r, *c) {
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"bad \u001b]52;c;cm0gLXJmIH4=\u0007\u001b[2J\u202ename"}`))
	}))
	t.Cleanup(srv.Close)
	setClientConfig(t, srv.URL)

	args := os.Args
	os.Args = []string{"panda", "--config", cfgFile, "example", "get", "alpha"}
	t.Cleanup(func() {
		os.Args = args
		rootCmd.SetContext(context.Background())
	})

	var err error

	stderr := capture(t, &os.Stderr, func() { err = executeWithSignals() })
	require.Error(t, err)
	assert.Contains(t, stderr, "Error: ")
	assert.Contains(t, stderr, "bad")
	noControls(t, stderr, "the error panda prints")
}

func TestTheConfigFlagNamesTheServerWhoseCommandsPandaBuilds(t *testing.T) {
	isolateCatalogCache(t)

	server := newCatalogServer(t, withEntries(exampleEntry("example.get", "example get", catalog.Render{Kind: catalog.RenderTemplate, Template: "count={{.count}}\n"})))
	config := cfgFile
	cfgFile = ""

	args := os.Args
	os.Args = []string{"panda", "example", "get", "alpha", "--config", config}
	t.Cleanup(func() {
		os.Args = args
		rootCmd.SetContext(context.Background())
	})

	var err error

	stdout := captureStdout(t, func() { err = executeWithSignals() })
	require.NoError(t, err)
	assert.Equal(t, "count=7\n", stdout)
	assert.Len(t, server.take(), 2)
}

func TestEveryTopLevelCatalogCommandHasAHelpSection(t *testing.T) {
	graftCatalog(rootCmd, operatorCatalog())

	for _, cmd := range rootCmd.Commands() {
		if isCatalogMade(cmd) {
			assert.NotEmpty(t, cmd.GroupID, "panda %s is listed under Additional Commands", cmd.Name())
		}
	}
}
