package cli

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	dockerclient "github.com/moby/moby/client"
	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/internal/github"
	"github.com/ethpandaops/panda/internal/version"
	"github.com/ethpandaops/panda/pkg/config"
)

const (
	binaryName = "panda"

	downloadTimeout = 5 * time.Minute
)

var (
	upgradeCLIOnly    bool
	upgradeServerOnly bool
	upgradeYes        bool
	upgradePrerelease bool
)

var upgradeCmd = &cobra.Command{
	GroupID: groupSetup,
	Use:     "upgrade",
	Short:   "Upgrade panda CLI and server to the latest version",
	Long: `Upgrade the panda CLI binary, server container, and docker-compose
configuration to the latest release.

By default, upgrades everything. Use flags to limit scope:
  panda upgrade               # upgrade CLI + server
  panda upgrade --cli-only    # only upgrade the CLI binary
  panda upgrade --server-only # only upgrade the server container
  panda upgrade --pre-release # accept pre-release builds (release candidates)`,
	Args: noArgs,
	RunE: runUpgrade,
}

func init() {
	rootCmd.AddCommand(upgradeCmd)
	upgradeCmd.Flags().BoolVar(&upgradeCLIOnly, "cli-only", false,
		"only upgrade the CLI binary")
	upgradeCmd.Flags().BoolVar(&upgradeServerOnly, "server-only", false,
		"only upgrade server containers and compose file")
	upgradeCmd.Flags().BoolVarP(&upgradeYes, "yes", "y", false,
		"skip confirmation prompt")
	upgradeCmd.Flags().BoolVar(&upgradePrerelease, "pre-release", false,
		"include pre-releases when resolving the latest version")
}

func runUpgrade(cmd *cobra.Command, _ []string) error {
	checker := github.NewReleaseChecker(github.RepoOwner, github.RepoName)
	baseCtx := commandContext(cmd)

	ctx, cancel := context.WithTimeout(baseCtx, 30*time.Second)
	defer cancel()

	fmt.Println("Checking for updates...")

	var (
		release *github.Release
		err     error
	)

	if upgradePrerelease {
		release, err = checker.LatestReleaseIncludingPrereleases(ctx)
	} else {
		release, err = checker.LatestRelease(ctx)
	}

	latest := version.Version
	if err == nil {
		latest = release.TagName
	}

	cliBehind := version.IsNewer(version.Version, latest)
	doCLI := cliBehind && !upgradeServerOnly
	doServer := !upgradeCLIOnly && (cliBehind || localServerBehind(baseCtx))

	if err != nil {
		if !doServer {
			return fmt.Errorf("checking for updates: %w", err)
		}

		fmt.Fprintf(os.Stderr, "Could not check for a newer release: %v\n", err)
	}

	if !doCLI && !doServer {
		fmt.Printf("Already up to date (%s).\n", version.Version)
		return nil
	}

	if !cliBehind {
		fmt.Printf("\nThe local server does not run this CLI's version (%s) yet, for example\n"+
			"because an earlier 'panda upgrade' stopped partway.\n", version.Version)
	}

	fmt.Printf("\nCurrent version: %s\n", version.Version)

	if release != nil {
		fmt.Printf("Latest version:  %s\n", latest)
	}

	fmt.Println()
	fmt.Println("Upgrade plan:")

	if doCLI {
		fmt.Printf("  CLI binary:        %s -> %s\n", version.Version, latest)
	}

	if doServer {
		targetVersion := version.Version
		if doCLI {
			targetVersion = latest
		}

		fmt.Printf("  Server container:  pull %s\n", serverImageForVersion(targetVersion))
		fmt.Println("  Docker Compose:    regenerate (pinned to this version)")
	}

	fmt.Println()

	if !upgradeYes {
		if !promptConfirm("Proceed?") {
			fmt.Println("Upgrade cancelled.")
			return nil
		}

		fmt.Println()
	}

	if doCLI {
		if err := downloadAndReplaceBinary(baseCtx, release); err != nil {
			return fmt.Errorf("upgrading CLI: %w", err)
		}
	}

	if doServer {
		if doCLI {
			err = execNewBinary(baseCtx, "server", "update")
		} else {
			err = upgradeServer(baseCtx)
		}

		if err != nil {
			return fmt.Errorf("upgrading server: %w\n\n  hint: run 'panda upgrade' again to finish the upgrade", err)
		}
	}

	fmt.Println()
	fmt.Println("Upgrade complete!")

	return nil
}

func downloadAndReplaceBinary(ctx context.Context, release *github.Release) error {
	asset, err := release.FindAsset(runtime.GOOS, runtime.GOARCH, binaryName)
	if err != nil {
		return err
	}

	fmt.Printf("Downloading %s %s for %s/%s...\n",
		binaryName, release.TagName, runtime.GOOS, runtime.GOARCH)

	tarballData, err := downloadURL(ctx, asset.BrowserDownloadURL)
	if err != nil {
		return fmt.Errorf("downloading binary: %w", err)
	}

	if err := verifyChecksum(ctx, release, asset.Name, tarballData); err != nil {
		return err
	}

	binaryData, err := extractFromTarGz(tarballData, binaryName)
	if err != nil {
		return fmt.Errorf("extracting binary: %w", err)
	}

	currentBinary, err := os.Executable()
	if err != nil {
		return fmt.Errorf("finding current binary: %w", err)
	}

	currentBinary, err = filepath.EvalSymlinks(currentBinary)
	if err != nil {
		return fmt.Errorf("resolving binary path: %w", err)
	}

	newPath := currentBinary + ".new"

	if err := os.WriteFile(newPath, binaryData, 0o755); err != nil {
		return fmt.Errorf("writing new binary: %w", err)
	}

	if err := os.Rename(newPath, currentBinary); err != nil {
		_ = os.Remove(newPath)

		if writeErr := os.WriteFile(currentBinary, binaryData, 0o755); writeErr != nil {
			return fmt.Errorf("replacing binary: %w", writeErr)
		}
	}

	fmt.Printf("CLI updated to %s\n", release.TagName)

	return nil
}

func upgradeServer(ctx context.Context) error {
	compose := resolveComposeFile()

	staged, err := stageComposeFile(compose)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(staged) }()

	fmt.Println("Pulling server image...")

	if err := dockerComposeRunner(ctx, staged, "pull"); err != nil {
		return err
	}

	migration, migrationErr := migrateProxyLogin(ctx)
	switch {
	case migrationErr == nil:
		recordLoginCheck()
	case !errors.Is(migrationErr, errProxyLoginUnknown):
		recordLoginCheck()
		warnLoginMigrationFailed(migrationErr)
	}

	if migration != nil {
		migration.printSummary()
		fmt.Println()
	}

	fmt.Println("Updating docker-compose.yaml...")

	if err := os.Rename(staged, compose); err != nil {
		return fmt.Errorf("writing compose file: %w", err)
	}

	fmt.Println("Restarting server...")

	if err := runComposeAndWait(
		ctx,
		compose,
		[]string{"up", "-d", "--force-recreate"},
		defaultServerHealthWaitTimeout,
	); err != nil {
		return err
	}

	if migration != nil {
		migration.signIn(ctx, true, true)
	}

	return nil
}

func stageComposeFile(compose string) (string, error) {
	content, err := composeFileContent(compose)
	if err != nil {
		return "", err
	}

	userConfigPath := filepath.Join(filepath.Dir(compose), config.UserConfigFilename)
	if _, err := os.Stat(userConfigPath); os.IsNotExist(err) {
		if writeErr := os.WriteFile(userConfigPath, []byte(config.UserConfigPlaceholder()), 0o644); writeErr != nil {
			return "", fmt.Errorf("creating user config placeholder: %w", writeErr)
		}
	}

	staged := compose + ".new"
	if err := os.WriteFile(staged, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("writing compose file: %w", err)
	}

	return staged, nil
}

func composeFileContent(compose string) (string, error) {
	configDir, err := filepath.Abs(filepath.Dir(compose))
	if err != nil {
		return "", fmt.Errorf("resolving config directory: %w", err)
	}

	return buildComposeTemplate(serverImageForVersion(version.Version), configDir), nil
}

func localServerBehind(ctx context.Context) bool {
	if !isReleaseVersion(version.Version) {
		return false
	}

	compose := resolveComposeFile()

	current, err := os.ReadFile(compose)
	if err != nil {
		return false
	}

	want, err := composeFileContent(compose)
	if err != nil {
		return false
	}

	if string(current) != want {
		return true
	}

	containers, err := listServerContainers(ctx)
	if err != nil {
		log.WithError(err).Debug("Could not list server containers")

		return false
	}

	image := serverImageForVersion(version.Version)

	for _, c := range containers {
		if c.Image != image || c.State != container.StateRunning {
			return true
		}
	}

	return false
}

func listServerContainers(ctx context.Context) ([]container.Summary, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	cli, err := newDockerClient()
	if err != nil {
		return nil, err
	}
	defer func() { _ = cli.Close() }()

	list, err := cli.ContainerList(ctx, dockerclient.ContainerListOptions{
		All:     true,
		Filters: make(dockerclient.Filters).Add("label", "com.docker.compose.service=panda-server"),
	})
	if err != nil {
		return nil, err
	}

	return list.Items, nil
}

func execNewBinary(ctx context.Context, args ...string) error {
	if ctx == nil {
		ctx = context.Background()
	}

	binary, err := os.Executable()
	if err != nil {
		return fmt.Errorf("finding binary: %w", err)
	}

	binary, err = filepath.EvalSymlinks(binary)
	if err != nil {
		return fmt.Errorf("resolving binary path: %w", err)
	}

	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin

	return cmd.Run()
}

func promptConfirm(prompt string) bool {
	fmt.Printf("%s [Y/n] ", prompt)

	scanner := bufio.NewScanner(os.Stdin)
	if !scanner.Scan() {
		return false
	}

	answer := strings.TrimSpace(strings.ToLower(scanner.Text()))

	return answer == "" || answer == "y" || answer == "yes"
}

func downloadURL(ctx context.Context, url string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}

	return io.ReadAll(resp.Body)
}

func verifyChecksum(
	ctx context.Context,
	release *github.Release,
	filename string,
	data []byte,
) error {
	checksumAsset, err := release.ChecksumsAsset()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Warning: no checksums.txt found, skipping verification")
		return nil
	}

	fmt.Println("Verifying checksum...")

	checksumData, err := downloadURL(ctx, checksumAsset.BrowserDownloadURL)
	if err != nil {
		return fmt.Errorf("downloading checksums: %w", err)
	}

	expected, err := findChecksum(string(checksumData), filename)
	if err != nil {
		return err
	}

	actual := sha256.Sum256(data)
	actualHex := hex.EncodeToString(actual[:])

	if actualHex != expected {
		return fmt.Errorf(
			"checksum mismatch for %s: expected %s, got %s",
			filename, expected, actualHex,
		)
	}

	return nil
}

func findChecksum(checksums, filename string) (string, error) {
	for line := range strings.SplitSeq(checksums, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		parts := strings.Fields(line)
		if len(parts) == 2 && parts[1] == filename {
			return parts[0], nil
		}
	}

	return "", fmt.Errorf("no checksum found for %s", filename)
}

func extractFromTarGz(data []byte, targetName string) ([]byte, error) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("opening gzip: %w", err)
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)

	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, fmt.Errorf("reading tar: %w", err)
		}

		if filepath.Base(header.Name) == targetName && header.Typeflag == tar.TypeReg {
			return io.ReadAll(tr)
		}
	}

	return nil, fmt.Errorf("file %q not found in archive", targetName)
}
