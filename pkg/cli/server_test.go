package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func setClientConfig(t *testing.T, serverURL string) {
	t.Helper()

	original := cfgFile
	path := filepath.Join(t.TempDir(), "config.yaml")
	data := []byte(fmt.Sprintf("server:\n  url: %q\n", serverURL))

	require.NoError(t, os.WriteFile(path, data, 0o600))

	cfgFile = path
	t.Cleanup(func() { cfgFile = original })
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	return capture(t, &os.Stdout, fn)
}

func capture(t *testing.T, file **os.File, fn func()) string {
	t.Helper()

	original := *file
	reader, writer, err := os.Pipe()
	require.NoError(t, err)

	output := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, reader)
		output <- buf.String()
	}()

	*file = writer
	defer func() { *file = original }()

	fn()

	require.NoError(t, writer.Close())

	return <-output
}

func TestServerReadinessRequiresMoreThanHealth(t *testing.T) {
	var probes atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/ready", func(w http.ResponseWriter, _ *http.Request) {
		if probes.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	setClientConfig(t, srv.URL)
	require.NoError(t, checkServerHealth(t.Context()))
	require.Error(t, waitForServerReady(t.Context(), 100*time.Millisecond))
	require.Positive(t, probes.Load())
	require.NoError(t, waitForServerReady(t.Context(), time.Second))
}
