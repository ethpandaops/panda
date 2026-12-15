package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

type testKubeconfig struct {
	CurrentContext string `yaml:"current-context"`
	Clusters       []struct {
		Name    string `yaml:"name"`
		Cluster struct {
			Server string `yaml:"server"`
			CAData string `yaml:"certificate-authority-data"`
		} `yaml:"cluster"`
	} `yaml:"clusters"`
	Contexts []struct {
		Name    string `yaml:"name"`
		Context struct {
			Cluster   string `yaml:"cluster"`
			User      string `yaml:"user"`
			Namespace string `yaml:"namespace"`
		} `yaml:"context"`
	} `yaml:"contexts"`
	Users []struct {
		Name string `yaml:"name"`
		User struct {
			Exec struct {
				APIVersion      string   `yaml:"apiVersion"`
				Command         string   `yaml:"command"`
				Args            []string `yaml:"args"`
				InteractiveMode string   `yaml:"interactiveMode"`
			} `yaml:"exec"`
		} `yaml:"user"`
	} `yaml:"users"`
}

func readTestKubeconfig(t *testing.T, path string) testKubeconfig {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	var k testKubeconfig
	require.NoError(t, yaml.Unmarshal(data, &k))

	return k
}

func pandaEntry(name, server string) kubeconfigEntry {
	return kubeconfigEntry{
		Name:    name,
		Server:  server,
		Command: "panda",
		Args:    []string{"kube", "token", "--issuer", "https://id.example.com/", "--client-id", "people", "--audience", "kubernetes-" + name},
	}
}

const existingKubeconfig = `# Managed by hand; keep this comment.
apiVersion: v1
kind: Config
current-context: work
clusters:
- name: work # the work cluster
  cluster:
    server: https://work.example.com
- name: eu
  cluster:
    server: https://old-eu.example.com
    certificate-authority-data: b2xk
contexts:
- name: work
  context:
    cluster: work
    user: work-admin
- name: eu
  context:
    cluster: eu
    user: eu
    namespace: team-a
users:
- name: work-admin
  user:
    token: not-a-real-token
- name: eu
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: /opt/panda/bin/panda
      args: [kube, token, --issuer, https://old.example.com/, --client-id, old, --audience, kubernetes-eu]
`

func TestWriteKubeconfigUpdatesItsEntriesAndKeepsTheRest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, []byte(existingKubeconfig), 0o644))

	entries := []kubeconfigEntry{pandaEntry("eu", "https://eu.example.com"), pandaEntry("us", "https://us.example.com")}

	changed, err := writeKubeconfig(path, entries)
	require.NoError(t, err)
	require.True(t, changed)

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	text := string(data)
	assert.Contains(t, text, "# Managed by hand; keep this comment.")
	assert.Contains(t, text, "# the work cluster")
	assert.Contains(t, text, "token: not-a-real-token")

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	k := readTestKubeconfig(t, path)
	assert.Equal(t, "work", k.CurrentContext, "panda never changes current-context")

	require.Len(t, k.Clusters, 3)
	assert.Equal(t, []string{"work", "eu", "us"}, []string{k.Clusters[0].Name, k.Clusters[1].Name, k.Clusters[2].Name})
	assert.Equal(t, "https://eu.example.com", k.Clusters[1].Cluster.Server)
	assert.Empty(t, k.Clusters[1].Cluster.CAData, "CA data the entry no longer has is removed")

	require.Len(t, k.Contexts, 3)
	assert.Equal(t, "team-a", k.Contexts[1].Context.Namespace, "a namespace set on panda's context survives")
	assert.Equal(t, "us", k.Contexts[2].Context.User)
	assert.Equal(t, "us", k.Contexts[2].Context.Cluster)

	require.Len(t, k.Users, 3)
	exec := k.Users[1].User.Exec
	assert.Equal(t, "panda", exec.Command)
	assert.Equal(t, entries[0].Args, exec.Args)
	assert.Equal(t, "Never", exec.InteractiveMode)
	assert.Equal(t, "client.authentication.k8s.io/v1", exec.APIVersion)

	changed, err = writeKubeconfig(path, entries)
	require.NoError(t, err)
	assert.False(t, changed, "a second run with the same entries changes nothing")

	again, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(data), string(again))
}

func TestWriteKubeconfigCreatesAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "config")

	entry := pandaEntry("eu", "https://eu.example.com")
	entry.CertificateAuthorityData = "Y2E="

	changed, err := writeKubeconfig(path, []kubeconfigEntry{entry})
	require.NoError(t, err)
	require.True(t, changed)

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	k := readTestKubeconfig(t, path)
	require.Len(t, k.Clusters, 1)
	assert.Equal(t, "Y2E=", k.Clusters[0].Cluster.CAData)
	assert.Empty(t, k.CurrentContext)

	_, err = os.Stat(path + ".lock")
	assert.True(t, os.IsNotExist(err), "the lock is released")
}

func TestWriteKubeconfigRefusesEntriesItDoesNotManage(t *testing.T) {
	tests := []struct {
		name       string
		kubeconfig string
		want       string
	}{
		{
			name: "user from another exec plugin",
			kubeconfig: `users:
- name: eu
  user:
    exec: {command: kubectl, args: [oidc-login, get-token]}
`,
			want: `user "eu"`,
		},
		{
			name: "context pointing at another user",
			kubeconfig: `contexts:
- name: eu
  context: {cluster: eu, user: admin}
users:
- name: eu
  user:
    exec: {command: panda, args: [kube, token]}
`,
			want: `context "eu"`,
		},
		{
			name: "cluster without panda's user",
			kubeconfig: `clusters:
- name: eu
  cluster: {server: https://elsewhere.example.com}
`,
			want: `cluster "eu"`,
		},
		{
			name: "panda-named command that is not kube token",
			kubeconfig: `users:
- name: eu
  user:
    exec: {command: panda, args: [token]}
`,
			want: `user "eu"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config")
			require.NoError(t, os.WriteFile(path, []byte(tt.kubeconfig), 0o600))

			_, err := writeKubeconfig(path, []kubeconfigEntry{pandaEntry("us", "https://us.example.com"), pandaEntry("eu", "https://eu.example.com")})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.Contains(t, err.Error(), "--cluster")

			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tt.kubeconfig, string(data), "nothing is written when an entry conflicts")
		})
	}
}

func TestWriteKubeconfigAdoptsClusterOfItsUserWithoutContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, []byte(`clusters:
- name: eu
  cluster: {server: https://old.example.com}
users:
- name: eu
  user:
    exec: {command: panda, args: [kube, token]}
`), 0o600))

	_, err := writeKubeconfig(path, []kubeconfigEntry{pandaEntry("eu", "https://eu.example.com")})
	require.NoError(t, err)

	k := readTestKubeconfig(t, path)
	require.Len(t, k.Contexts, 1)
	assert.Equal(t, "https://eu.example.com", k.Clusters[0].Cluster.Server)
}

func TestWriteKubeconfigWaitsForKubectlLock(t *testing.T) {
	original := kubeconfigLockWait
	kubeconfigLockWait = 300 * time.Millisecond

	t.Cleanup(func() { kubeconfigLockWait = original })

	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path+".lock", nil, 0o600))

	_, err := writeKubeconfig(path, []kubeconfigEntry{pandaEntry("eu", "https://eu.example.com")})
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), path+".lock"), err.Error())

	_, statErr := os.Stat(path)
	assert.True(t, os.IsNotExist(statErr), "nothing is written while kubectl holds the lock")

	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = os.Remove(path + ".lock")
	}()

	_, err = writeKubeconfig(path, []kubeconfigEntry{pandaEntry("eu", "https://eu.example.com")})
	require.NoError(t, err, "panda writes once the lock is released")
}

func TestKubeconfigPath(t *testing.T) {
	t.Setenv("HOME", "/home/example")
	t.Setenv("KUBECONFIG", "")

	path, err := kubeconfigPath("")
	require.NoError(t, err)
	assert.Equal(t, "/home/example/.kube/config", path)

	t.Setenv("KUBECONFIG", string(os.PathListSeparator)+"/tmp/a"+string(os.PathListSeparator)+"/tmp/b")

	path, err = kubeconfigPath("")
	require.NoError(t, err)
	assert.Equal(t, "/tmp/a", path)

	path, err = kubeconfigPath("/tmp/flag")
	require.NoError(t, err)
	assert.Equal(t, "/tmp/flag", path)
}
