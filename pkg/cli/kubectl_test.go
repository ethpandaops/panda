package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fakeKubectlOnPath(t *testing.T, gitVersion string) string {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "kubectl")
	script := "#!/bin/sh\necho '{\"clientVersion\":{\"major\":\"1\",\"gitVersion\":\"" + gitVersion + "\"}}'\n"

	require.NoError(t, os.WriteFile(path, []byte(script), 0o755))
	t.Setenv("PATH", dir)

	return path
}

func kubectlDownloads(t *testing.T, binary string) *atomic.Int32 {
	t.Helper()

	var hits atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)

		if r.URL.Path != "/bin/"+runtime.GOOS+"/"+runtime.GOARCH+"/kubectl" {
			http.NotFound(w, r)

			return
		}

		_, _ = io.WriteString(w, binary)
	}))
	t.Cleanup(server.Close)

	sum := sha256.Sum256([]byte("pinned kubectl"))
	originalURL, originalSums := kubectlDownloadURL, kubectlSHA256
	kubectlDownloadURL = server.URL + "/bin"
	kubectlSHA256 = map[string]string{runtime.GOOS + "/" + runtime.GOARCH: hex.EncodeToString(sum[:])}

	t.Cleanup(func() { kubectlDownloadURL, kubectlSHA256 = originalURL, originalSums })
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	return &hits
}

func TestKubectlRunsANewEnoughKubectlFromPath(t *testing.T) {
	hits := kubectlDownloads(t, "pinned kubectl")
	onPath := fakeKubectlOnPath(t, "v1.31.0-gke.1")

	path, err := kubectlBinary(context.Background(), io.Discard)
	require.NoError(t, err)
	assert.Equal(t, onPath, path)
	assert.Zero(t, hits.Load())
}

func TestKubectlDownloadsThePinnedKubectlOnceWhenPathHasAnOldOne(t *testing.T) {
	hits := kubectlDownloads(t, "pinned kubectl")
	fakeKubectlOnPath(t, "v1.30.9")

	path, err := kubectlBinary(context.Background(), io.Discard)
	require.NoError(t, err)

	cache, err := os.UserCacheDir()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(cache, "panda", "bin", "kubectl"), path)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "pinned kubectl", string(data))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())

	_, err = kubectlBinary(context.Background(), io.Discard)
	require.NoError(t, err)
	assert.Equal(t, int32(1), hits.Load(), "a verified download is reused")

	require.NoError(t, os.WriteFile(path, []byte("tampered"), 0o755))

	_, err = kubectlBinary(context.Background(), io.Discard)
	require.NoError(t, err)
	assert.Equal(t, int32(2), hits.Load(), "a cached binary that no longer matches is downloaded again")
}

func TestKubectlRefusesADownloadWithTheWrongHash(t *testing.T) {
	kubectlDownloads(t, "something else")
	t.Setenv("PATH", t.TempDir())

	_, err := kubectlBinary(context.Background(), io.Discard)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SHA-256")

	cache, err := os.UserCacheDir()
	require.NoError(t, err)

	entries, err := os.ReadDir(filepath.Join(cache, "panda", "bin"))
	require.NoError(t, err)
	assert.Empty(t, entries, "nothing unverified is left behind")
}
