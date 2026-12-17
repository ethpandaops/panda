package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/internal/version"
)

func setUpgradeTestInstall(t *testing.T, cliVersion string) string {
	t.Helper()

	originalVersion, originalCompose := version.Version, composeFile
	version.Version = cliVersion
	composeFile = filepath.Join(t.TempDir(), "docker-compose.yaml")

	t.Cleanup(func() { version.Version, composeFile = originalVersion, originalCompose })

	return composeFile
}

func setServerContainers(t *testing.T, containers []container.Summary, err error) {
	t.Helper()

	original := listServerContainers
	listServerContainers = func(context.Context) ([]container.Summary, error) { return containers, err }

	t.Cleanup(func() { listServerContainers = original })
}

func TestUpgradeServerLeavesInstallUntouchedWhenPullFails(t *testing.T) {
	compose := setUpgradeTestInstall(t, "0.50.0")
	oldCompose := []byte("services:\n  panda-server:\n    image: ethpandaops/panda:server-0.44.0\n")
	require.NoError(t, os.WriteFile(compose, oldCompose, 0o644))

	originalRunner := dockerComposeRunner
	t.Cleanup(func() { dockerComposeRunner = originalRunner })

	var calls [][]string
	dockerComposeRunner = func(_ context.Context, file string, args ...string) error {
		calls = append(calls, append([]string{filepath.Base(file)}, args...))

		return errors.New("signal: interrupt")
	}

	captureStdout(t, func() {
		require.Error(t, upgradeServer(context.Background()))
	})

	got, err := os.ReadFile(compose)
	require.NoError(t, err)
	assert.Equal(t, string(oldCompose), string(got), "the old compose file must keep the old server runnable")
	assert.Equal(t, [][]string{{"docker-compose.yaml.new", "pull"}}, calls, "nothing may touch the running server before the pull finishes")
	assert.NoFileExists(t, compose+".new")
}

func TestLocalServerBehind(t *testing.T) {
	current := "ethpandaops/panda:server-0.50.0"
	running := container.Summary{Image: current, State: container.StateRunning}

	tests := []struct {
		name         string
		staleCompose bool
		noCompose    bool
		containers   []container.Summary
		listErr      error
		wantBehind   bool
	}{
		{name: "running this version", containers: []container.Summary{running}},
		{name: "stopped with panda server stop", containers: nil},
		{name: "no local server", noCompose: true},
		{name: "docker unavailable", listErr: errors.New("daemon down")},
		{name: "compose file from the old version", staleCompose: true, containers: []container.Summary{running}, wantBehind: true},
		{
			name:       "pull finished but old server still running",
			containers: []container.Summary{{Image: "ethpandaops/panda:server-0.44.0", State: container.StateRunning}},
			wantBehind: true,
		},
		{
			name: "recreate stopped partway",
			containers: []container.Summary{
				{Image: "ethpandaops/panda:server-0.44.0", State: container.StateExited},
				{Image: current, State: container.StateCreated},
			},
			wantBehind: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			compose := setUpgradeTestInstall(t, "0.50.0")
			setServerContainers(t, tt.containers, tt.listErr)

			switch {
			case tt.noCompose:
			case tt.staleCompose:
				require.NoError(t, os.WriteFile(compose, []byte("services: {}\n"), 0o644))
			default:
				content, err := composeFileContent(compose)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(compose, []byte(content), 0o644))
			}

			assert.Equal(t, tt.wantBehind, localServerBehind(context.Background()))
		})
	}
}
