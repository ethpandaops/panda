package sshaccess

import (
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func newPublicKey(t *testing.T) ssh.PublicKey {
	t.Helper()

	public, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	key, err := ssh.NewPublicKey(public)
	require.NoError(t, err)

	return key
}

func TestSSHKeepsTheLastKnownHostWhenTheFileLacksAFinalNewline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssh_known_hosts")
	old := newPublicKey(t)
	require.NoError(t, os.WriteFile(path, []byte(strings.TrimSpace("old.lab "+string(ssh.MarshalAuthorizedKey(old)))), 0o600))

	known := KnownHosts{Path: path, Notify: io.Discard}

	check, _, err := known.callback("new.lab:22")
	require.NoError(t, err)
	require.NoError(t, check("new.lab:22", &net.TCPAddr{}, newPublicKey(t)))

	check, _, err = known.callback("old.lab:22")
	require.NoError(t, err)
	assert.ErrorContains(t, check("old.lab:22", &net.TCPAddr{}, newPublicKey(t)), "doesn't match",
		"recording a new host must not unpin the one on the unterminated last line")
}
