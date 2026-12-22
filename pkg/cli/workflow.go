package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
)

var (
	workflowInputs     []string
	workflowInputFiles []string
	workflowWait       bool
)

var workflowRunCmd = &cobra.Command{
	Use:   "run <id>",
	Short: "Dispatch a workflow with inputs from flags or files, and optionally wait for it",
	Long: `Dispatch a GitHub Actions workflow through the proxy. Only workflows the
proxy operator has configured, and that you have been granted, are available,
and each accepts only the inputs it declares: see panda workflows list -o json.

Examples:
  panda workflows run <id> --input mode=full
  panda workflows run <id> --input-file client_config=clients.yaml --wait`,
	Args: cobra.ExactArgs(1),
	RunE: runWorkflowRun,
}

func init() {
	operationGroupCmd("workflows").AddCommand(workflowRunCmd)

	workflowRunCmd.Flags().StringArrayVar(&workflowInputs, "input", nil, "workflow input as name=value (repeatable)")
	workflowRunCmd.Flags().StringArrayVar(&workflowInputFiles, "input-file", nil, "workflow input as name=path, read from the file (repeatable)")
	workflowRunCmd.Flags().BoolVar(&workflowWait, "wait", false, "block until the run completes")
}

func printWorkflowRun(run operations.WorkflowRun) error {
	fmt.Printf("run=%d status=%s conclusion=%s url=%s\n", run.RunID, run.Status, run.Conclusion, run.HTMLURL)

	return nil
}

func runWorkflowRun(cmd *cobra.Command, args []string) error {
	inputs, err := parseWorkflowInputs(workflowInputs, workflowInputFiles)
	if err != nil {
		return err
	}

	ctx := commandContext(cmd)
	id := args[0]

	var resp operations.WorkflowDispatch
	if err := callOperation(ctx, operations.WorkflowsDispatch.ID, operations.WorkflowsDispatchArgs{Workflow: id, Inputs: inputs}, &resp); err != nil {
		return fmt.Errorf("dispatching workflow %s: %w", id, err)
	}

	if !workflowWait || resp.RunID == 0 {
		if isJSON() {
			return printJSON(resp)
		}

		url := resp.RunURL
		if url == "" {
			url = resp.WorkflowURL
		}

		fmt.Printf("Dispatched %s\n  url: %s\n", id, url)

		if resp.RunID > 0 {
			fmt.Printf("  run: %d (panda workflows run-status %s %d)\n", resp.RunID, id, resp.RunID)
		} else if workflowWait {
			fmt.Fprintln(os.Stderr, "Run ID not available yet, cannot wait for completion")
		}

		return nil
	}

	fmt.Fprintf(os.Stderr, "Dispatched %s (run %d), waiting for completion...\n  url: %s\n", id, resp.RunID, resp.RunURL)

	status, err := pollWorkflowRun(ctx, id, resp.RunID)
	if err != nil {
		return fmt.Errorf("polling run %d: %w", resp.RunID, err)
	}

	if isJSON() {
		return printJSON(status)
	}

	_ = printWorkflowRun(status)

	if status.Conclusion != "success" {
		return fmt.Errorf("run %d finished with conclusion %s", status.RunID, status.Conclusion)
	}

	return nil
}

func parseWorkflowInputs(values, files []string) (map[string]string, error) {
	inputs := make(map[string]string, len(values)+len(files))

	set := func(flag, raw string, read func(string) (string, error)) error {
		name, value, ok := strings.Cut(raw, "=")
		if !ok || name == "" {
			return fmt.Errorf("--%s %q: expected name=value", flag, raw)
		}

		if _, dup := inputs[name]; dup {
			return fmt.Errorf("input %q is given more than once", name)
		}

		value, err := read(value)
		if err != nil {
			return fmt.Errorf("--%s %s: %w", flag, name, err)
		}

		inputs[name] = value

		return nil
	}

	for _, raw := range values {
		if err := set("input", raw, func(v string) (string, error) { return v, nil }); err != nil {
			return nil, err
		}
	}

	for _, raw := range files {
		if err := set("input-file", raw, func(path string) (string, error) {
			data, err := os.ReadFile(path)

			return string(data), err
		}); err != nil {
			return nil, err
		}
	}

	return inputs, nil
}

func pollWorkflowRun(ctx context.Context, id string, runID int64) (operations.WorkflowRun, error) {
	ticker := time.NewTicker(buildPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return operations.WorkflowRun{}, ctx.Err()
		case <-ticker.C:
			var status operations.WorkflowRun
			if err := callOperation(ctx, operations.WorkflowsRunStatus.ID, operations.WorkflowsRunStatusArgs{Workflow: id, RunID: runID}, &status); err != nil {
				fmt.Fprintf(os.Stderr, "  (status check failed: %v, retrying...)\n", err)
				continue
			}

			if status.Status == "completed" {
				return status, nil
			}

			fmt.Fprintf(os.Stderr, "  status: %s\n", status.Status)
		}
	}
}
