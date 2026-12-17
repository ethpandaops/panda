package cli

import (
	"context"
	"fmt"
	"os"
	"strconv"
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

var workflowCmd = &cobra.Command{
	GroupID: groupWorkflow,
	Use:     "workflow",
	Short:   "Dispatch the GitHub Actions workflows you have been granted",
	Long: `Dispatch GitHub Actions workflows through the proxy. Only workflows the
proxy operator has configured, and that you have been granted, are available,
and each accepts only the inputs it declares.

Examples:
  panda workflow list
  panda workflow run <id> --input mode=full
  panda workflow run <id> --input-file client_config=clients.yaml --wait
  panda workflow status <id> <run-id>`,
}

var workflowListCmd = adapt(&cobra.Command{
	Use:   "list",
	Short: "List the workflows you may dispatch and their inputs",
	Args:  cobra.NoArgs,
}, operations.WorkflowsList, func([]string) (struct{}, error) { return struct{}{}, nil }, printWorkflows)

var workflowRunCmd = &cobra.Command{
	Use:   "run <id>",
	Short: "Dispatch a workflow",
	Args:  cobra.ExactArgs(1),
	RunE:  runWorkflowRun,
}

var workflowStatusCmd = adapt(&cobra.Command{
	Use:   "status <id> <run-id>",
	Short: "Check the status of a workflow run",
	Args:  cobra.ExactArgs(2),
}, operations.WorkflowsRunStatus, func(args []string) (operations.WorkflowsRunStatusArgs, error) {
	runID, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil {
		return operations.WorkflowsRunStatusArgs{}, fmt.Errorf("invalid run ID: %w", err)
	}

	return operations.WorkflowsRunStatusArgs{Workflow: args[0], RunID: runID}, nil
}, printWorkflowRun)

func init() {
	covers(workflowRunCmd, operations.WorkflowsDispatch.Definition)

	rootCmd.AddCommand(workflowCmd)
	workflowCmd.AddCommand(workflowListCmd, workflowRunCmd, workflowStatusCmd)

	workflowRunCmd.Flags().StringArrayVar(&workflowInputs, "input", nil, "workflow input as name=value (repeatable)")
	workflowRunCmd.Flags().StringArrayVar(&workflowInputFiles, "input-file", nil, "workflow input as name=path, read from the file (repeatable)")
	workflowRunCmd.Flags().BoolVar(&workflowWait, "wait", false, "block until the run completes")
}

func printWorkflows(list operations.Workflows) error {
	if len(list.Workflows) == 0 {
		fmt.Println("No workflows are available to you.")

		return nil
	}

	for i, workflow := range list.Workflows {
		if i > 0 {
			fmt.Println()
		}

		fmt.Printf("%s  %s/%s@%s\n", workflow.ID, workflow.Repository, workflow.Workflow, workflow.Ref)

		if workflow.Description != "" {
			fmt.Printf("  %s\n", workflow.Description)
		}

		for _, input := range workflow.Inputs {
			fmt.Printf("  --input %s  %s\n", input.Name, describeWorkflowInput(input))
		}
	}

	return nil
}

func printWorkflowRun(run operations.WorkflowRun) error {
	fmt.Printf("run=%d status=%s conclusion=%s url=%s\n", run.RunID, run.Status, run.Conclusion, run.HTMLURL)

	return nil
}

func describeWorkflowInput(input operations.WorkflowInput) string {
	var parts []string

	switch {
	case input.Value != nil:
		parts = append(parts, fmt.Sprintf("fixed to %q", *input.Value))
	case len(input.Enum) > 0:
		parts = append(parts, "one of "+strings.Join(input.Enum, ", "))
	case input.Pattern != "":
		parts = append(parts, "matching "+input.Pattern)
	case input.Format != "":
		parts = append(parts, input.Format+" checked against a schema")
	}

	if input.Required {
		parts = append(parts, "required")
	}

	if input.Description != "" {
		parts = append(parts, input.Description)
	}

	return strings.Join(parts, "; ")
}

func runWorkflowRun(cmd *cobra.Command, args []string) error {
	inputs, err := parseWorkflowInputs(workflowInputs, workflowInputFiles)
	if err != nil {
		return err
	}

	ctx := commandContext(cmd)
	id := args[0]

	dispatched, err := call(ctx, operations.WorkflowsDispatch, operations.WorkflowsDispatchArgs{Workflow: id, Inputs: inputs})
	if err != nil {
		return fmt.Errorf("dispatching workflow %s: %w", id, err)
	}

	resp := dispatched.value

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
			fmt.Printf("  run: %d (panda workflow status %s %d)\n", resp.RunID, id, resp.RunID)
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
			status, err := call(ctx, operations.WorkflowsRunStatus, operations.WorkflowsRunStatusArgs{Workflow: id, RunID: runID})
			if err != nil {
				fmt.Fprintf(os.Stderr, "  (status check failed: %v, retrying...)\n", err)
				continue
			}

			if status.value.Status == "completed" {
				return status.value, nil
			}

			fmt.Fprintf(os.Stderr, "  status: %s\n", status.value.Status)
		}
	}
}
