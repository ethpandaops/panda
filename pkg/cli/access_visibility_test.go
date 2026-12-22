package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAccessCommandVisibility(t *testing.T) {
	restore := func(t *testing.T) {
		t.Helper()

		origCfgFile := cfgFile
		origKube, origKubectl, origSSH, origAccess := kubeCmd.Hidden, kubectlCmd.Hidden, sshCmd.Hidden, accessCmd.Hidden

		t.Cleanup(func() {
			cfgFile = origCfgFile
			kubeCmd.Hidden = origKube
			kubectlCmd.Hidden = origKubectl
			sshCmd.Hidden = origSSH
			accessCmd.Hidden = origAccess
		})
	}

	t.Run("hidden when neither config nor pins have access", func(t *testing.T) {
		restore(t)
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		t.Setenv("PANDA_CONFIG", filepath.Join(dir, "panda", "config.yaml"))
		cfgFile = ""

		configureAccessCommandVisibility(nil)

		assert.True(t, kubeCmd.Hidden)
		assert.True(t, kubectlCmd.Hidden)
		assert.True(t, sshCmd.Hidden)

		var help bytes.Buffer
		rootCmd.SetOut(&help)
		t.Cleanup(func() { rootCmd.SetOut(nil) })
		require.NoError(t, rootCmd.Usage())

		assert.NotContains(t, help.String(), "\n  kube ")
		assert.NotContains(t, help.String(), "\n  kubectl ")
		assert.NotContains(t, help.String(), "\n  ssh ")
		assert.NotContains(t, help.String(), "\n  access ")
	})

	t.Run("local kubernetes config shows kube and kubectl only", func(t *testing.T) {
		restore(t)
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		cfgPath := filepath.Join(dir, "config.yaml")
		require.NoError(t, os.WriteFile(cfgPath, []byte(`access:
  - issuer_url: https://id.example.com/
    client_id: people
    kubernetes:
      - name: demo
        server: https://demo.example.com
        audience: kubernetes-demo
`), 0o600))
		cfgFile = ""

		configureAccessCommandVisibility([]string{"--config", cfgPath})

		assert.False(t, kubeCmd.Hidden)
		assert.False(t, kubectlCmd.Hidden)
		assert.True(t, sshCmd.Hidden)
	})

	t.Run("local ssh config shows ssh only", func(t *testing.T) {
		restore(t)
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		cfgPath := filepath.Join(dir, "config.yaml")
		require.NoError(t, os.WriteFile(cfgPath, []byte(`access:
  - issuer_url: https://id.example.com/
    client_id: people
    ssh:
      ca_url: https://ca.example.com
      audience: ssh-ca
      domains: [example-cluster]
`), 0o600))
		cfgFile = ""

		configureAccessCommandVisibility([]string{"--config=" + cfgPath})

		assert.True(t, kubeCmd.Hidden)
		assert.True(t, kubectlCmd.Hidden)
		assert.False(t, sshCmd.Hidden)
	})

	t.Run("local approvals config shows access only", func(t *testing.T) {
		restore(t)
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		cfgPath := filepath.Join(dir, "config.yaml")
		require.NoError(t, os.WriteFile(cfgPath, []byte(`access:
  - issuer_url: https://id.example.com/
    client_id: people
    approvals:
      url: https://approvals.example.com
      audience: approvals
`), 0o600))
		cfgFile = ""

		configureAccessCommandVisibility([]string{"--config", cfgPath})

		assert.True(t, kubeCmd.Hidden)
		assert.True(t, kubectlCmd.Hidden)
		assert.True(t, sshCmd.Hidden)
		assert.False(t, accessCmd.Hidden)
	})

	t.Run("bare local access entry shows both kube and ssh", func(t *testing.T) {
		restore(t)
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		cfgPath := filepath.Join(dir, "config.yaml")
		require.NoError(t, os.WriteFile(cfgPath, []byte(`access:
  - issuer_url: https://id.example.com/
    client_id: panda-agent
`), 0o600))
		cfgFile = ""

		configureAccessCommandVisibility([]string{"--config", cfgPath})

		assert.False(t, kubeCmd.Hidden)
		assert.False(t, kubectlCmd.Hidden)
		assert.False(t, sshCmd.Hidden)
		assert.True(t, accessCmd.Hidden)
	})

	t.Run("pins from proxy sign-in reveal configured surfaces", func(t *testing.T) {
		restore(t)
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		t.Setenv("PANDA_CONFIG", filepath.Join(dir, "panda", "config.yaml"))
		cfgFile = ""

		pinsDir := filepath.Join(dir, "panda")
		require.NoError(t, os.MkdirAll(pinsDir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(pinsDir, "access_pins.json"), []byte(`{
  "clusters": {
    "demo": {
      "issuer_url": "https://id.example.com/",
      "client_id": "people",
      "server": "https://demo.example.com"
    }
  }
}`), 0o600))

		configureAccessCommandVisibility(nil)

		assert.False(t, kubeCmd.Hidden)
		assert.False(t, kubectlCmd.Hidden)
		assert.True(t, sshCmd.Hidden)
	})

	t.Run("pinned ssh domains reveal ssh only", func(t *testing.T) {
		restore(t)
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		t.Setenv("PANDA_CONFIG", filepath.Join(dir, "panda", "config.yaml"))
		cfgFile = ""

		pinsDir := filepath.Join(dir, "panda")
		require.NoError(t, os.MkdirAll(pinsDir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(pinsDir, "access_pins.json"), []byte(`{
  "ssh": {
    "example-cluster": {
      "issuer_url": "https://id.example.com/",
      "client_id": "people",
      "ca_url": "https://ca.example.com"
    }
  }
}`), 0o600))

		configureAccessCommandVisibility(nil)

		assert.True(t, kubeCmd.Hidden)
		assert.True(t, kubectlCmd.Hidden)
		assert.False(t, sshCmd.Hidden)
	})

	t.Run("shell completion parses --config before trailing prefix", func(t *testing.T) {
		restore(t)
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		cfgPath := filepath.Join(dir, "config.yaml")
		require.NoError(t, os.WriteFile(cfgPath, []byte(`access:
  - issuer_url: https://id.example.com/
    client_id: people
    kubernetes:
      - name: demo
        server: https://demo.example.com
        audience: kubernetes-demo
`), 0o600))
		cfgFile = ""

		configureAccessCommandVisibility([]string{cobra.ShellCompRequestCmd, "--config", cfgPath, ""})

		assert.False(t, kubeCmd.Hidden)
		assert.False(t, kubectlCmd.Hidden)
		assert.True(t, sshCmd.Hidden)
	})

	t.Run("hidden commands remain directly callable", func(t *testing.T) {
		restore(t)
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		t.Setenv("PANDA_CONFIG", filepath.Join(dir, "panda", "config.yaml"))
		cfgFile = ""

		configureAccessCommandVisibility(nil)

		for _, args := range [][]string{{"kube"}, {"kubectl"}, {"ssh"}, {"kube", "setup"}, {"ssh", "cert"}} {
			cmd, _, err := rootCmd.Find(args)
			require.NoError(t, err, "args=%v", args)
			assert.NotNil(t, cmd)
			assert.Equal(t, args[len(args)-1], cmd.Name())
		}
	})
}
