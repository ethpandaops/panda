package kubectl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

const killDelay = 2 * time.Second

// Server is the API server a command runs against and the bearer token it runs
// with.
type Server struct {
	URL                      string
	CertificateAuthorityData string
	Token                    string
}

// Run runs c with the kubectl at binary and returns its exit code. kubectl reads
// its configuration from memory, never from disk, and gets nothing of this
// process's environment but the location of the system's certificates.
func (c Command) Run(ctx context.Context, binary string, server Server, stdout, stderr io.Writer) (int, error) {
	config, err := kubeconfig(server)
	if err != nil {
		return 0, err
	}

	file, err := memoryFile("kubeconfig", config)
	if err != nil {
		return 0, fmt.Errorf("holding the kubeconfig in memory: %w", err)
	}
	defer func() { _ = file.Close() }()

	cmd := exec.CommandContext(ctx, binary, c.args...)
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = killDelay
	cmd.ExtraFiles = []*os.File{file}
	cmd.Env = []string{"KUBECONFIG=/proc/self/fd/3", "HOME=/nonexistent", "KUBERC=off", "GOMEMLIMIT=256MiB"}

	for _, name := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}

	err = cmd.Run()

	var exit *exec.ExitError

	switch {
	case ctx.Err() != nil:
		return 0, ctx.Err()
	case errors.As(err, &exit):
		return exit.ExitCode(), nil
	default:
		return 0, err
	}
}

func kubeconfig(server Server) ([]byte, error) {
	cluster := map[string]any{"server": server.URL}
	if server.CertificateAuthorityData != "" {
		cluster["certificate-authority-data"] = server.CertificateAuthorityData
	}

	return json.Marshal(map[string]any{
		"apiVersion":      "v1",
		"kind":            "Config",
		"current-context": "panda",
		"clusters":        []any{map[string]any{"name": "panda", "cluster": cluster}},
		"users":           []any{map[string]any{"name": "panda", "user": map[string]any{"token": server.Token}}},
		"contexts":        []any{map[string]any{"name": "panda", "context": map[string]any{"cluster": "panda", "user": "panda"}}},
	})
}
