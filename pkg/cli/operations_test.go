package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/pkg/operations"
)

func testCommand() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	return cmd
}

type operationServer struct {
	contentType, answer string

	path, args string
}

func serveOperations(t *testing.T, contentType, answer string) *operationServer {
	t.Helper()

	s := &operationServer{contentType: contentType, answer: answer}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Args json.RawMessage `json:"args"`
		}

		_ = json.NewDecoder(r.Body).Decode(&body)
		s.path, s.args = r.Method+" "+r.URL.Path, string(body.Args)

		w.Header().Set("Content-Type", s.contentType)
		_, _ = io.WriteString(w, s.answer)
	}))
	t.Cleanup(server.Close)
	setClientConfig(t, server.URL)

	return s
}

func runOperationCmd(t *testing.T, format, id string, args ...string) (string, error) {
	t.Helper()

	def, ok := knownOperation(id)
	require.True(t, ok, id)

	outputFormat = format
	t.Cleanup(func() { outputFormat = "text" })

	cmd := newOperationCmd(def, "run", nil, nil)
	cmd.SetArgs(args)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true

	var err error

	out := captureStdout(t, func() { err = cmd.ExecuteContext(context.Background()) })

	return out, err
}

func TestEveryOperationHasACommandOrAReasonForNone(t *testing.T) {
	for _, def := range operations.Declared() {
		group, name, _ := strings.Cut(def.ID, ".")
		cmd, _, _ := rootCmd.Find([]string{kebab(group), kebab(name)})
		found := cmd.Name() == kebab(name) && cmd.RunE != nil

		assert.Equal(t, def.NoCommand == "", found, "%s: has a command: %v; NoCommand: %q", def.ID, found, def.NoCommand)
	}

	for _, svc := range devnet.Services {
		for _, op := range svc.Operations {
			cmd, _, _ := rootCmd.Find([]string{svc.Name, "<network>", op.Command})
			assert.Equal(t, op.Command, cmd.Name(), op.ID)
		}
	}

	for prefix, cmd := range operationGroupCmds {
		assert.NotEmpty(t, cmd.Short, "add %s to operationGroups", prefix)
	}
}

func TestGeneratedCommandsSendTheArgumentsTyped(t *testing.T) {
	server := serveOperations(t, "application/json", `{}`)

	for _, tc := range []struct {
		id   string
		args []string
		want string
	}{
		{"dora.get_slot", []string{"hoodi", "15901999"}, `{"network":"hoodi","slot_or_hash":"15901999"}`},
		{"network.list", []string{"--active=false", "--devnets-only"}, `{"active":false,"devnets_only":true}`},
		{"forky.list_frames", []string{"hoodi", "--slot", "0", "--labels", "a", "--labels", "b,c"}, `{"network":"hoodi","slot":0,"labels":["a","b,c"]}`},
		{"tracoor.list_unique_values", []string{"hoodi", "beacon_state", "node", "slot"}, `{"network":"hoodi","artifact":"beacon_state","fields":["node","slot"]}`},
		{"cbt.debug_coverage", []string{"hoodi", "db.t", "18446744073709551615"}, `{"network":"hoodi","id":"db.t","position":18446744073709551615}`},
		{"prometheus.query_range", []string{"ds", "up", "--step", "30s"}, `{"datasource":"ds","query":"up","step":"30s"}`},
		{"clickhouse.query", []string{"ds", "SELECT 1", "--param", "s=15901999", "--param", `{"ids":[1,9007199254740993]}`}, `{"datasource":"ds","sql":"SELECT 1","parameters":{"s":"15901999","ids":[1,9007199254740993]}}`},
		{"ethnode.execution_rpc", []string{"hoodi", "lb", "eth_call", "--params", `[{"to":"0x02"},"latest"]`}, `{"network":"hoodi","instance":"lb","method":"eth_call","params":[{"to":"0x02"},"latest"]}`},
		{"devnet.request", []string{"d", "spamoor", "/api/x", "--method", "POST", "--body", `{"n":1}`, "--query", "a=b"}, `{"network":"d","service":"spamoor","path":"/api/x","method":"POST","body":{"n":1},"query":{"a":"b"}}`},
	} {
		_, err := runOperationCmd(t, "text", tc.id, tc.args...)
		require.NoError(t, err, tc.id)
		assert.Equal(t, "POST /api/v2/operations/"+tc.id, server.path)
		assert.JSONEq(t, tc.want, server.args, tc.id)
	}

	server.path = ""

	for id, args := range map[string][]string{
		"cbt.debug_coverage":     {"hoodi", "db.t", "1.5"},
		"network.list":           {"--active=maybe"},
		"prometheus.query_range": {"ds", "up"},
		"dora.get_slot":          {"hoodi"},
		"clickhouse.query":       {"ds", "SELECT 1", "--param", "novalue"},
	} {
		_, err := runOperationCmd(t, "text", id, args...)
		assert.Error(t, err, "%s %v", id, args)
	}

	assert.Empty(t, server.path, "a command line that does not parse reached the server")
}

func TestDevnetCommandsTakeTheNetworkFirst(t *testing.T) {
	server := serveOperations(t, "application/json", `{}`)

	run := func(args ...string) error {
		bindDevnetNetwork(args)
		rootCmd.SetArgs(args)
		t.Cleanup(func() { rootCmd.SetArgs(nil) })

		var err error

		captureStdout(t, func() { err = rootCmd.ExecuteContext(context.Background()) })

		return err
	}

	require.NoError(t, run("--config", cfgFile, "spamoor", "my-devnet", "update-spammer", "12", "--body-config", "a: 1"))
	assert.Equal(t, "POST /api/v2/operations/spamoor.update_spammer", server.path)
	assert.JSONEq(t, `{"network":"my-devnet","id":12,"config":"a: 1"}`, server.args)
}

func TestDevnetTokenPrintsTheTokenAloneInText(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"devnets", "token"})
	require.NoError(t, err)

	t.Cleanup(func() { outputFormat = "text" })

	for _, tc := range []struct{ format, answer, want string }{
		{"text", `{"token":"eyJ.a.b","user":"alice"}`, "eyJ.a.b\n"},
		{"json", `{"token":"eyJ.a.b","user":"alice"}`, "{\n  \"token\": \"eyJ.a.b\",\n  \"user\": \"alice\"\n}\n"},
		{"text", `{"token":""}`, ""},
	} {
		serveOperations(t, "application/json", tc.answer)

		outputFormat = tc.format
		out := captureStdout(t, func() { err = cmd.RunE(cmd, []string{"d"}) })
		assert.Equal(t, tc.want, out)
		assert.Equal(t, tc.want == "", err != nil, "%v", err)
	}
}

func TestResultsPrintAsATableJSONOrBytes(t *testing.T) {
	const (
		slot = `{"status":"OK","data":{"slot":18446744073709551615,"pq":{"xmss_signature":"0x01"}}}`
		list = `{"networks":[{"id":"hoodi","chain_id":560048,"forks":["a"]},{"id":"evil\u001b[2J","chain_id":null}],"groups":[]}`
	)

	for _, tc := range []struct {
		name, format, id, contentType, answer, want string
		args                                        []string
	}{
		{"an object stays JSON with every field and digit", "text", "dora.get_slot", "application/json", slot,
			"{\n  \"status\": \"OK\",\n  \"data\": {\n    \"slot\": 18446744073709551615,\n    \"pq\": {\n      \"xmss_signature\": \"0x01\"\n    }\n  }\n}\n", []string{"n", "1"}},
		{"a list is a table without terminal controls", "text", "network.list", "application/json", list, "ID       CHAIN_ID\nhoodi    560048\nevil[2J  -\n", nil},
		{"a link is its bare URL", "text", "block_archive.link", "application/json", `{"url":"https://a.example/1","download_url":"https://a.example/2"}`, "https://a.example/1\n", []string{"n", "1", "0x"}},
		{"a link is an object in JSON", "json", "tracoor.download_url", "application/json", `{"url":"https://a.example/1"}`, "{\n  \"url\": \"https://a.example/1\"\n}\n", []string{"n", "beacon_state", "x"}},
		{"rows print as ClickHouse sent them", "text", "clickhouse.query", "text/tab-separated-values", "a\tb\n1\t\\N\n", "a\tb\n1\t\\N\n", []string{"ds", "SELECT 1"}},
		{"bytes are written unchanged", "json", "block_archive.download_ssz", "application/octet-stream", "\x00\xff\n", "\x00\xff\n", []string{"n", "1", "0x"}},
	} {
		serveOperations(t, tc.contentType, tc.answer)

		out, err := runOperationCmd(t, tc.format, tc.id, tc.args...)
		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.want, out, tc.name)
	}
}

func TestClickHouseJSONOutputAsksForTypedRows(t *testing.T) {
	server := serveOperations(t, "application/json", `{"meta":[{"name":"slot","type":"UInt64"}],"data":[{"slot":15900001}],"rows":1}`)

	out, err := runOperationCmd(t, "json", "clickhouse.query", "ds", "SELECT 1")
	require.NoError(t, err)
	assert.Contains(t, server.args, `"format":"JSON"`)
	assert.Contains(t, out, `"slot": 15900001`)

	_, err = runOperationCmd(t, "json", "clickhouse.query", "ds", "SELECT 1", "--format", "CSV")
	require.NoError(t, err)
	assert.Contains(t, server.args, `"format":"CSV"`)
}

func TestAnOlderServerIsNamedAsTheProblem(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	setClientConfig(t, server.URL)

	_, err := runOperationCmd(t, "text", "dora.get_slot", "hoodi", "1")
	require.ErrorContains(t, err, "newer than the panda server")
	require.ErrorContains(t, err, "panda upgrade")
}

func TestUploadRefusesAPreviewOnAnotherSite(t *testing.T) {
	file := filepath.Join(t.TempDir(), "report.html")
	require.NoError(t, os.WriteFile(file, []byte("<h1>gas</h1>"), 0o600))

	var opened []string

	browser := openBrowser
	openBrowser = func(url string) error { opened = append(opened, url); return nil }
	t.Cleanup(func() { openBrowser = browser })

	for _, preview := range []string{"@evil.example/phish", ".evil.example/phish", "0/phish"} {
		server := serveOperations(t, "application/json", `{"upload_url":"http://localhost/upload/tok","id":"abc","preview_path":"`+preview+`"}`)

		var err error

		out := captureStdout(t, func() { err = uploadOne(testCommand(), file, true) })
		require.ErrorContains(t, err, "another site", preview)
		assert.Empty(t, out, preview)
		assert.Equal(t, "PUT /upload/tok", server.path)
	}

	assert.Empty(t, opened, "panda opened a page the server chose on another site")
}

func TestATerminalGetsNoControlCharactersAndAPipeGetsEveryByte(t *testing.T) {
	const raw = "\x1b]0;t\x07\x1b[31m\u009b\u202e"

	onTerminal := stdoutIsTerminal
	t.Cleanup(func() { stdoutIsTerminal = onTerminal })

	encoded, err := json.Marshal(raw)
	require.NoError(t, err)

	for _, tc := range []struct {
		name, format, id, contentType, answer, terminal, pipe string
		args                                                  []string
	}{
		{"rows", "text", "clickhouse.query", "text/tab-separated-values", "a\tb\n" + raw + "1\t2\n", "a\tb\n]0;t[31m1\t2\n", "a\tb\n" + raw + "1\t2\n", []string{"ds", "SELECT 1"}},
		{"invalid JSON", "json", "dora.get_slot", "application/json", "{" + raw, "{]0;t[31m\n", "{" + raw + "\n", []string{"n", "1"}},
		{"valid JSON", "json", "dora.get_slot", "application/json", "[\"\u009b1\"]", "[\n  \"1\"\n]\n", "[\n  \"\u009b1\"\n]\n", []string{"n", "1"}},
		{"a header", "text", "network.list", "application/json", `[{` + string(encoded) + `:1}]`, "]0;T[31M\n1\n", "]0;T[31M\n1\n", nil},
		{"a link", "text", "tracoor.download_url", "application/json", `{"url":` + string(encoded) + `}`, "]0;t[31m\n", "]0;t[31m\n", []string{"n", "beacon_state", "x"}},
	} {
		serveOperations(t, tc.contentType, tc.answer)

		for terminal, want := range map[bool]string{true: tc.terminal, false: tc.pipe} {
			stdoutIsTerminal = func() bool { return terminal }

			out, err := runOperationCmd(t, tc.format, tc.id, tc.args...)
			require.NoError(t, err, tc.name)
			assert.Equal(t, want, out, "%s, terminal %v", tc.name, terminal)
		}
	}

	serveOperations(t, "application/json", `[{"a":1,`+string(encoded)+`:{}}]`)

	hidden := capture(t, &os.Stderr, func() { _, err = runOperationCmd(t, "text", "network.list") })
	require.NoError(t, err)
	assert.Equal(t, "Not shown: ]0;t[31m. -o json prints the whole answer.\n", hidden)

	failure, err := json.Marshal(map[string]string{"error": raw + "bad\nError: other"})
	require.NoError(t, err)
	assert.Equal(t, "HTTP 400: ]0;t[31mbad\n  Error: other", decodeAPIError(http.StatusBadRequest, failure).Error())
}
