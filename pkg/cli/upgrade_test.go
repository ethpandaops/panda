package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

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

func TestUpgradeServerLeavesInstallUntouchedWhenPullFails(t *testing.T) {
	compose := setUpgradeTestInstall(t, "0.50.0")
	oldCompose := []byte("services:\n  panda-server:\n    image: ethpandaops/panda:server-0.44.0\n")
	require.NoError(t, os.WriteFile(compose, oldCompose, 0o644))

	originalRunner := dockerComposeRunner
	t.Cleanup(func() { dockerComposeRunner = originalRunner })

	interrupted := errors.New("signal: interrupt")
	dockerComposeRunner = func(_ context.Context, file string, args ...string) error {
		require.Equal(t, []string{"pull"}, args)
		require.NotEqual(t, compose, file)
		staged, err := os.ReadFile(file)
		require.NoError(t, err)
		require.Contains(t, string(staged), "server-0.50.0")
		return interrupted
	}

	captureStdout(t, func() {
		require.ErrorIs(t, upgradeServer(context.Background()), interrupted)
	})

	got, err := os.ReadFile(compose)
	require.NoError(t, err)
	assert.Equal(t, string(oldCompose), string(got), "the old compose file must keep the old server runnable")
	assert.NoFileExists(t, compose+".new")
}
