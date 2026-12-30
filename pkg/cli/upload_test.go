package cli

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfirmDeleteDefaultsToKeep(t *testing.T) {
	cases := map[string]bool{"y\n": true, "YES\n": true, "yes\n": true, "\n": false, "n\n": false, "sure\n": false, "": false}

	for in, want := range cases {
		if got := confirmDelete(bufio.NewScanner(strings.NewReader(in)), "panda/uploads/ab12cd/report.html"); got != want {
			t.Errorf("confirmDelete(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestUploadCreatesALinkAndSendsTheFileThroughIt(t *testing.T) {
	file := filepath.Join(t.TempDir(), "report.html")
	require.NoError(t, os.WriteFile(file, []byte("<h1>gas</h1>"), 0o600))

	var (
		created []string
		sent    []string
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/operations/uploads.create":
			created = append(created, string(body))
			_, _ = io.WriteString(w, `{"upload_url":"https://panda.elsewhere.example/upload/tok123","method":"PUT","max_bytes":100000000,"expires_at":"2026-12-17T10:00:00Z","next":"PUT it"}`)
		case r.Method == http.MethodPut && r.URL.Path == "/upload/tok123":
			sent = append(sent, string(body))
			_, _ = io.WriteString(w, `{"id":"abc","name":"report.html","content_type":"text/html","preview_path":"/u/abc","preview_url":"https://panda.elsewhere.example/u/abc","next":"send it"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/uploads/publish":
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":"your account may not publish uploads"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	setClientConfig(t, server.URL)

	uploadNoOpen = true
	t.Cleanup(func() { uploadNoOpen = false })

	var err error

	out := captureStdout(t, func() { err = uploadOne(testCommand(), file, true) })
	require.NoError(t, err)
	assert.Equal(t, []string{`{"args":{"name":"report.html"}}`}, created, "the recipe asks uploads.create for a link, without the content")
	assert.Equal(t, []string{"<h1>gas</h1>"}, sent, "the file goes to the link on the configured server")
	assert.Equal(t, server.URL+"/u/abc\n", out)

	uploadPublic = true
	t.Cleanup(func() { uploadPublic = false })

	err = uploadOne(testCommand(), file, true)
	require.ErrorContains(t, err, "your account may not publish uploads")
	require.ErrorContains(t, err, server.URL+"/u/abc", "a refused publish must name the private link")
}
