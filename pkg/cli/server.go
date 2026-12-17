package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/configpath"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

var (
	composeFile         string
	dockerComposeRunner = runDockerComposeContext
)

const (
	defaultServerHealthWaitTimeout = 5 * time.Minute
	serverHealthPollInterval       = 10 * time.Second
	serverHealthProgressInterval   = 10 * time.Second
)

var serverCmd = &cobra.Command{
	GroupID: groupSetup,
	Use:     "server",
	Short:   "Manage the local panda server",
	Long: `Manage the local panda server lifecycle via Docker Compose.

Examples:
  panda server start
  panda server stop
  panda server status
  panda server logs`,
}

var serverStartCmd = &cobra.Command{
	Use:   "start",
	Short: "Start the server containers",
	RunE:  runServerStart,
}

var serverStopCmd = &cobra.Command{
	Use:   "stop",
	Short: "Stop the server containers",
	RunE:  runServerStop,
}

var serverRestartCmd = &cobra.Command{
	Use:   "restart",
	Short: "Restart the server containers",
	RunE:  runServerRestart,
}

var serverStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show server container and health status",
	RunE:  runServerStatus,
}

var serverLogsCmd = &cobra.Command{
	Use:   "logs",
	Short: "Stream server container logs",
	RunE:  runServerLogs,
}

var serverUpdateCmd = &cobra.Command{
	Use:   "update",
	Short: "Pull latest images and restart",
	RunE:  runServerUpdate,
}

func init() {
	rootCmd.AddCommand(serverCmd)
	serverCmd.AddCommand(serverStartCmd)
	serverCmd.AddCommand(serverStopCmd)
	serverCmd.AddCommand(serverRestartCmd)
	serverCmd.AddCommand(serverStatusCmd)
	serverCmd.AddCommand(serverLogsCmd)
	serverCmd.AddCommand(serverUpdateCmd)

	serverCmd.PersistentFlags().StringVar(
		&composeFile,
		"compose-file",
		"",
		"path to docker-compose.yaml (default: ~/.config/panda/docker-compose.yaml)",
	)
}

func runServerStart(cmd *cobra.Command, _ []string) error {
	fmt.Println("Starting server...")

	return runComposeAndWait(
		commandContext(cmd),
		resolveComposeFile(),
		[]string{"up", "-d", "--force-recreate"},
		defaultServerHealthWaitTimeout,
	)
}

func runServerStop(_ *cobra.Command, _ []string) error {
	return runDockerCompose(resolveComposeFile(), "down")
}

func runServerRestart(cmd *cobra.Command, _ []string) error {
	fmt.Println("Restarting server...")

	return runComposeAndWait(
		commandContext(cmd),
		resolveComposeFile(),
		[]string{"restart"},
		defaultServerHealthWaitTimeout,
	)
}

func runServerStatus(cmd *cobra.Command, _ []string) error {
	if err := runDockerCompose(resolveComposeFile(), "ps"); err != nil {
		return err
	}

	fmt.Println()

	printHealthStatus(commandContext(cmd))

	printAuthStatus()

	printProxyURL()

	return nil
}

type serverHealthConfigError struct {
	err error
}

func (e *serverHealthConfigError) Error() string {
	return fmt.Sprintf("load client config: %v", e.err)
}

func (e *serverHealthConfigError) Unwrap() error {
	return e.err
}

type serverHealthRequestError struct {
	err error
}

func (e *serverHealthRequestError) Error() string {
	return fmt.Sprintf("check server health: %v", e.err)
}

func (e *serverHealthRequestError) Unwrap() error {
	return e.err
}

type serverHealthStatusError struct {
	statusCode int
}

func (e *serverHealthStatusError) Error() string {
	return fmt.Sprintf("server health returned HTTP %d", e.statusCode)
}

func checkServerHealth(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	cfg, err := config.LoadClient(cfgFile)
	if err != nil {
		return &serverHealthConfigError{err: err}
	}

	healthURL := strings.TrimRight(cfg.ServerURL(), "/") + "/health"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
	if err != nil {
		return &serverHealthRequestError{err: err}
	}

	client := &http.Client{Timeout: 5 * time.Second}

	resp, err := client.Do(req)
	if err != nil {
		return &serverHealthRequestError{err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return &serverHealthStatusError{statusCode: resp.StatusCode}
	}

	return nil
}

func checkServerReady(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	cfg, err := config.LoadClient(cfgFile)
	if err != nil {
		return &serverHealthConfigError{err: err}
	}

	readyURL := strings.TrimRight(cfg.ServerURL(), "/") + "/ready"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, readyURL, nil)
	if err != nil {
		return &serverHealthRequestError{err: err}
	}

	client := &http.Client{Timeout: 5 * time.Second}

	resp, err := client.Do(req)
	if err != nil {
		return &serverHealthRequestError{err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return &serverHealthStatusError{statusCode: resp.StatusCode}
	}

	return nil
}

func waitForServerReady(ctx context.Context, timeout time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}

	if timeout <= 0 {
		timeout = defaultServerHealthWaitTimeout
	}

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	deadline := time.Now().Add(timeout)
	nextProgressAt := time.Now().Add(serverHealthProgressInterval)
	var lastErr error

	for {
		err := checkServerReady(waitCtx)
		if err == nil {
			return nil
		}

		var configErr *serverHealthConfigError
		if errors.As(err, &configErr) {
			return fmt.Errorf("cannot check server readiness: %w", err)
		}

		lastErr = err

		now := time.Now()
		if !now.Before(nextProgressAt) {
			remaining := max(time.Until(deadline).Round(time.Second), 0)

			fmt.Printf("Still waiting for server to become ready... (%s remaining)\n", remaining)
			nextProgressAt = now.Add(serverHealthProgressInterval)
		}

		timer := time.NewTimer(serverHealthPollInterval)
		select {
		case <-waitCtx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}

			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf(
					"server did not become ready within %s (last check: %v). Check logs with 'panda server logs'",
					timeout,
					lastErr,
				)
			}

			return fmt.Errorf("server readiness wait canceled: %w", waitCtx.Err())
		case <-timer.C:
		}
	}
}

func runComposeAndWait(ctx context.Context, composeFile string, composeArgs []string, timeout time.Duration) error {
	if err := dockerComposeRunner(ctx, composeFile, composeArgs...); err != nil {
		return err
	}

	fmt.Println("Waiting for server to become ready...")

	if err := waitForServerReady(ctx, timeout); err != nil {
		return err
	}

	fmt.Println("Server ready.")

	return nil
}

func commandContext(cmd *cobra.Command) context.Context {
	if cmd != nil && cmd.Context() != nil {
		return cmd.Context()
	}

	return context.Background()
}

func runServerLogs(_ *cobra.Command, _ []string) error {
	return runDockerCompose(resolveComposeFile(), "logs", "-f")
}

func runServerUpdate(cmd *cobra.Command, _ []string) error {
	return upgradeServer(commandContext(cmd))
}

func resolveComposeFile() string {
	if composeFile != "" {
		return composeFile
	}

	return filepath.Join(
		configpath.DefaultConfigDir(),
		"docker-compose.yaml",
	)
}

func composeOverrideFile(compose string) string {
	override := filepath.Join(filepath.Dir(compose), "docker-compose.override.yaml")

	if _, err := os.Stat(override); err != nil {
		return ""
	}

	return override
}

func runDockerCompose(compose string, args ...string) error {
	return runDockerComposeContext(context.Background(), compose, args...)
}

func runDockerComposeContext(ctx context.Context, compose string, args ...string) error {
	if ctx == nil {
		ctx = context.Background()
	}

	fullArgs := make([]string, 0, len(args)+5)
	fullArgs = append(fullArgs, "compose", "-f", compose)

	if override := composeOverrideFile(compose); override != "" {
		fullArgs = append(fullArgs, "-f", override)
	}

	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, "docker", fullArgs...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin

	log.WithField("command", "docker "+strings.Join(fullArgs, " ")).
		Debug("Running docker compose")

	if err := cmd.Run(); err != nil {
		return fmt.Errorf(
			"docker compose %s failed: %w",
			strings.Join(args, " "),
			err,
		)
	}

	return nil
}

func printHealthStatus(ctx context.Context) {
	err := checkServerHealth(ctx)
	if err == nil {
		fmt.Println("Health: Healthy")
		return
	}

	var configErr *serverHealthConfigError
	if errors.As(err, &configErr) {
		fmt.Println("Health: Unknown (config not loaded)")
		return
	}

	var statusErr *serverHealthStatusError
	if errors.As(err, &statusErr) {
		fmt.Printf("Health: Unhealthy (HTTP %d)\n", statusErr.statusCode)
		return
	}

	fmt.Println("Health: Unreachable")
}

func printAuthStatus() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var st serverapi.AuthStatusResponse
	if err := serverGetJSON(ctx, "/api/v1/auth/status", nil, &st); err != nil {
		fmt.Println("Auth: Unknown (server not running)")
		return
	}

	if !st.Enabled {
		fmt.Println("Auth: Not configured")
		return
	}

	if st.Authenticated {
		fmt.Println("Auth: Authenticated")
	} else {
		fmt.Println("Auth: Not authenticated (run 'panda auth login')")
	}
}

func printProxyURL() {
	cfg, err := config.LoadClient(cfgFile)
	if err != nil {
		return
	}

	if cfg.Proxy.URL != "" {
		fmt.Printf("Proxy: %s\n", cfg.Proxy.URL)
	} else {
		fmt.Println("Proxy: Not configured")
	}
}
