// Package kubectl finds or downloads kubectl.
package kubectl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

const (
	// Version is the kubectl panda downloads.
	Version = "v1.36.8"

	minMinor = 31

	versionTimeout = 10 * time.Second
)

var (
	downloadURL = "https://dl.k8s.io/release/" + Version + "/bin"

	checksums = map[string]string{
		"linux/amd64":  "ce77dd448bc306a1dee7b5913fa805b2dd1d6039340b8032b17be1b1c0c79f4d",
		"linux/arm64":  "3ad73beb978d0457a1f5368c79dd8bbc0b2205bce24ed74c7a14c305bb7b7beb",
		"darwin/amd64": "3266fe6a3af0e866d93ec3d81fe2d46b75469f673d03054911918f9f2e7623fd",
		"darwin/arm64": "b25a51b25b06b80e594916ed7eea9011db3847f10cd12e1c9bf7010084961fb8",
	}
)

// Binary returns the path of the kubectl on PATH when it is 1.31 or newer, and
// otherwise of the pinned one in the user's cache directory, which it downloads
// and checks first, telling progress.
func Binary(ctx context.Context, progress io.Writer) (string, error) {
	if path, err := exec.LookPath("kubectl"); err == nil && newEnough(ctx, path) {
		return path, nil
	}

	platform := runtime.GOOS + "/" + runtime.GOARCH

	want, ok := checksums[platform]
	if !ok {
		return "", fmt.Errorf("panda has no kubectl download for %s; install kubectl 1.%d or newer", platform, minMinor)
	}

	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("finding cache directory: %w", err)
	}

	path := filepath.Join(cache, "panda", "bin", "kubectl")

	if sum, err := fileSHA256(path); err == nil && sum == want {
		return path, nil
	}

	_, _ = fmt.Fprintf(progress, "Downloading kubectl %s to %s\n", Version, path)

	if err := download(ctx, downloadURL+"/"+platform+"/kubectl", path, want); err != nil {
		return "", fmt.Errorf("downloading kubectl %s: %w", Version, err)
	}

	return path, nil
}

func newEnough(ctx context.Context, path string) bool {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, path, "version", "--client", "--output=json").Output()
	if err != nil {
		return false
	}

	var version struct {
		ClientVersion struct {
			GitVersion string `json:"gitVersion"`
		} `json:"clientVersion"`
	}

	if json.Unmarshal(out, &version) != nil {
		return false
	}

	var major, minor int
	if _, err := fmt.Sscanf(version.ClientVersion.GitVersion, "v%d.%d", &major, &minor); err != nil {
		return false
	}

	return major > 1 || (major == 1 && minor >= minMinor)
}

func download(ctx context.Context, url, path, want string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s returned status %d", url, resp.StatusCode)
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".kubectl-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()

	hash := sha256.New()

	_, err = io.Copy(io.MultiWriter(tmp, hash), resp.Body)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		return err
	}

	if got := hex.EncodeToString(hash.Sum(nil)); got != want {
		return fmt.Errorf("%s has SHA-256 %s, want %s", url, got, want)
	}

	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}

	return os.Rename(tmp.Name(), path)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return "", err
	}

	return hex.EncodeToString(hash.Sum(nil)), nil
}
