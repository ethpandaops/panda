package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestInitInstallation(t *testing.T) {
	dir := t.TempDir()
	proxy := httptest.NewServer(http.NotFoundHandler())
	defer proxy.Close()
	args := []string{"init", "--dir", dir, "--skip-docker", "--skip-start", "--skip-auth", "--proxy-url", proxy.URL}
	for _, name := range []string{"dir", "skip-docker", "skip-start", "skip-auth", "proxy-url", "force"} {
		f := initCmd.Flags().Lookup(name)
		old, changed := f.Value.String(), f.Changed
		t.Cleanup(func() { require.NoError(t, f.Value.Set(old)); f.Changed = changed })
	}
	config := filepath.Join(dir, "config.yaml")
	compose := filepath.Join(dir, "docker-compose.yaml")
	read := func(path string) []byte {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		return b
	}
	for _, path := range []string{config, compose} {
		require.NoError(t, os.WriteFile(path, []byte("local"), 0600))
	}
	_, _, err := runPandaCommand(t, args...)
	require.NoError(t, err)
	for _, path := range []string{config, compose} {
		require.Equal(t, "local", string(read(path)))
	}
	_, _, err = runPandaCommand(t, append(args, "--force")...)
	require.NoError(t, err)
	var cfg struct{ Proxy struct{ URL string } }
	require.NoError(t, yaml.Unmarshal(read(config), &cfg))
	require.Equal(t, proxy.URL, cfg.Proxy.URL)
	var stack struct {
		Services map[string]struct{ Ports, Volumes []string }
	}
	require.NoError(t, yaml.Unmarshal(read(compose), &stack))
	server := stack.Services["panda-server"]
	require.Equal(t, []string{"127.0.0.1:2480:2480"}, server.Ports)
	for _, name := range []string{"config.yaml", "config.user.yaml"} {
		require.Contains(t, server.Volumes, filepath.Join(dir, name)+":/app/"+name+":ro")
	}
	for _, volume := range server.Volumes {
		require.NotContains(t, volume, "docker.sock")
	}
}
