package cli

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
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

const (
	kubectlVersion = "v1.36.8"

	// kubectl 1.31 is the first release that runs exec, attach, cp and
	// port-forward over WebSockets by default. Proxies in front of API
	// servers, such as Cloudflare, pass WebSockets but drop SPDY upgrades.
	kubectlMinMinor = 31

	kubectlVersionTimeout = 10 * time.Second
)

var (
	kubectlDownloadURL = "https://dl.k8s.io/release/" + kubectlVersion + "/bin"

	kubectlSHA256 = map[string]string{
		"linux/amd64":  "ce77dd448bc306a1dee7b5913fa805b2dd1d6039340b8032b17be1b1c0c79f4d",
		"linux/arm64":  "3ad73beb978d0457a1f5368c79dd8bbc0b2205bce24ed74c7a14c305bb7b7beb",
		"darwin/amd64": "3266fe6a3af0e866d93ec3d81fe2d46b75469f673d03054911918f9f2e7623fd",
		"darwin/arm64": "b25a51b25b06b80e594916ed7eea9011db3847f10cd12e1c9bf7010084961fb8",
	}
)

var kubectlCmd = &cobra.Command{
	GroupID: groupSetup,
	Use:     "kubectl [args...]",
	Short:   "Run kubectl 1.31 or newer, downloading it when yours is older",
	Long: `Run kubectl with your arguments, unchanged.

panda runs the kubectl on your PATH when it is 1.31 or newer, the first
release that runs exec, attach, cp and port-forward over WebSockets, which
proxies in front of API servers let through. Otherwise it downloads kubectl
` + kubectlVersion + ` once, checks it against the SHA-256 built into panda, and keeps
it in the panda/bin folder of your cache directory (~/.cache on Linux).

kubectl reads the kubeconfig 'panda login' and 'panda kube setup' write, so
its contexts get their tokens from 'panda kube token'.`,
	DisableFlagParsing: true,
	RunE:               runKubectl,
}

func init() {
	rootCmd.AddCommand(kubectlCmd)
}

func runKubectl(cmd *cobra.Command, args []string) error {
	path, err := kubectlBinary(commandContext(cmd), cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	return syscall.Exec(path, append([]string{"kubectl"}, args...), os.Environ())
}

func kubectlBinary(ctx context.Context, progress io.Writer) (string, error) {
	if path, err := exec.LookPath("kubectl"); err == nil && kubectlNewEnough(ctx, path) {
		return path, nil
	}

	platform := runtime.GOOS + "/" + runtime.GOARCH

	want, ok := kubectlSHA256[platform]
	if !ok {
		return "", fmt.Errorf("panda has no kubectl download for %s; install kubectl 1.%d or newer", platform, kubectlMinMinor)
	}

	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("finding cache directory: %w", err)
	}

	path := filepath.Join(cache, "panda", "bin", "kubectl")

	if sum, err := fileSHA256(path); err == nil && sum == want {
		return path, nil
	}

	_, _ = fmt.Fprintf(progress, "Downloading kubectl %s to %s\n", kubectlVersion, path)

	if err := downloadKubectl(ctx, kubectlDownloadURL+"/"+platform+"/kubectl", path, want); err != nil {
		return "", fmt.Errorf("downloading kubectl %s: %w", kubectlVersion, err)
	}

	return path, nil
}

func kubectlNewEnough(ctx context.Context, path string) bool {
	ctx, cancel := context.WithTimeout(ctx, kubectlVersionTimeout)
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

	return major > 1 || (major == 1 && minor >= kubectlMinMinor)
}

func downloadKubectl(ctx context.Context, url, path, want string) error {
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
