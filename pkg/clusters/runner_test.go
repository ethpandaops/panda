package clusters

import (
	"context"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/kubectl"
)

func testConfig() Config {
	return Config{
		Entry: access.Entry{
			IssuerURL: "https://id.example.com/", ClientID: "clusters",
			Kubernetes: []access.Cluster{{Name: "blue", Server: "https://blue.example.com", Audience: "kubernetes-blue"}},
			SSH:        &access.SSH{CAURL: "https://ca.example.com", Audience: "ssh-ca", User: "root", Domains: []string{"lab"}},
		},
		ClientSecret:  "secret",
		EncryptionKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
		Groups:        []string{"operators"},
	}
}

func testRunner(t *testing.T, script string) (*Runner, func(ctx context.Context, person string, timeout time.Duration) (Output, error)) {
	t.Helper()

	dir := t.TempDir()
	script = "#!/bin/sh\nif [ \"$1\" = version ]; then echo '{\"clientVersion\":{\"gitVersion\":\"v1.36.0\"}}'; exit 0; fi\n" + script
	require.NoError(t, os.WriteFile(filepath.Join(dir, "kubectl"), []byte(script), 0o755))
	t.Setenv("PATH", dir)

	log := logrus.New()
	log.SetOutput(io.Discard)

	r := New(log, testConfig(), dir)
	command, err := kubectl.Parse([]string{"get", "pods"})
	require.NoError(t, err)

	return r, func(ctx context.Context, person string, timeout time.Duration) (Output, error) {
		caller := Caller{Principal: person, Token: func(context.Context, string) (string, error) { return "token", nil }}

		return r.Kubectl(ctx, caller, "blue", command, timeout)
	}
}

func TestACommandThatTakesTooLongIsStoppedWithWhatItPrinted(t *testing.T) {
	_, run := testRunner(t, "echo partial\nexec /bin/sleep 60\n")

	started := time.Now()
	out, err := run(t.Context(), "alice", 300*time.Millisecond)
	require.NoError(t, err)
	assert.Equal(t, Output{ExitCode: -1, Stdout: "partial\n", TimedOut: true}, out)
	assert.Less(t, time.Since(started), 10*time.Second)

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()

	_, err = run(ctx, "alice", time.Minute)
	assert.ErrorIs(t, err, context.DeadlineExceeded, "a caller who left gets no result")
}

func TestOutputIsCutAtTheLimit(t *testing.T) {
	_, run := testRunner(t, "/usr/bin/head -c 40000 /dev/zero | /usr/bin/tr '\\0' a\n/usr/bin/head -c 40000 /dev/zero | /usr/bin/tr '\\0' b >&2\nexit 4\n")

	out, err := run(t.Context(), "alice", 0)
	require.NoError(t, err)
	assert.True(t, out.Truncated)
	assert.Equal(t, 4, out.ExitCode, "the command still runs to its end")
	assert.Equal(t, maxOutput, len(out.Stdout)+len(out.Stderr))
}

func TestOnlySoManyCommandsRunAtOnce(t *testing.T) {
	r, run := testRunner(t, "")

	var held []func()

	hold := func(person string, want bool) {
		t.Helper()

		release, err := r.acquire(person)
		if want {
			require.NoError(t, err)
			held = append(held, release)
		} else {
			require.ErrorIs(t, err, ErrBusy)
		}
	}

	for range maxPerPerson {
		hold("alice", true)
	}

	hold("alice", false)

	_, err := run(t.Context(), "alice", 0)
	require.ErrorIs(t, err, ErrBusy)

	_, err = run(t.Context(), "bob", 0)
	require.NoError(t, err)

	for _, person := range []string{"bob", "carol", "dave"} {
		for range maxPerPerson {
			hold(person, true)
		}
	}

	hold("erin", false)

	for _, release := range held {
		release()
	}

	_, err = run(t.Context(), "alice", 0)
	require.NoError(t, err)
	assert.Empty(t, r.running)
}

func TestConfigNeedsWhoMayUseItAndAPinnedJumpHost(t *testing.T) {
	t.Parallel()

	valid := testConfig()
	require.NoError(t, valid.Validate())
	assert.True(t, valid.Admits([]string{"others", "operators"}))
	assert.False(t, valid.Admits([]string{"others"}))
	assert.False(t, valid.Admits(nil))
	assert.False(t, (*Config)(nil).Admits([]string{"operators"}))

	for want, change := range map[string]func(*Config){
		"groups":         func(c *Config) { c.Groups = nil },
		"groups must":    func(c *Config) { c.Groups = []string{"operators", " "} },
		"client_secret":  func(c *Config) { c.ClientSecret = "" },
		"encryption_key": func(c *Config) { c.EncryptionKey = "c2hvcnQ=" },
		"https URL":      func(c *Config) { c.Kubernetes[0].Server = "http://blue.example.com" },
		"jump_host_key":  func(c *Config) { c.SSH.Jump = "jump@jump.example.com" },
		"ssh.user":       func(c *Config) { c.SSH.User = "" },
		"subject token":  func(c *Config) { c.SubjectTokenCommand = "id" },
		"kubernetes or ": func(c *Config) { c.Kubernetes, c.SSH = nil, nil },
	} {
		c := testConfig()
		change(&c)
		assert.ErrorContains(t, c.Validate(), strings.TrimSpace(want))
	}
}
