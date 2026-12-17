package operations

type WorkflowsRunStatusArgs struct {
	Workflow string `json:"workflow" required:"true" description:"Workflow id from workflows.list"`
	RunID    int64  `json:"run_id" required:"true" description:"Run id from workflows.dispatch"`
}

type WorkflowsDispatchArgs struct {
	Workflow string            `json:"workflow" required:"true" description:"Workflow id from workflows.list"`
	Inputs   map[string]string `json:"inputs,omitempty" description:"Workflow inputs as listed by workflows.list"`
}

// Workflows lists the GitHub workflows the proxy lets the caller dispatch.
type Workflows struct {
	Workflows []Workflow `json:"workflows" required:"true"`
}

type Workflow struct {
	ID          string          `json:"id" required:"true"`
	Description string          `json:"description,omitempty"`
	Repository  string          `json:"repository" required:"true"`
	Workflow    string          `json:"workflow" required:"true"`
	Ref         string          `json:"ref" required:"true"`
	Inputs      []WorkflowInput `json:"inputs,omitempty"`
}

// WorkflowInput is one input a workflow accepts. Value is set when the proxy
// fixes the input; Enum, Pattern or Format constrain the others.
type WorkflowInput struct {
	Name        string   `json:"name" required:"true"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Value       *string  `json:"value,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
	Format      string   `json:"format,omitempty"`
	MaxLength   int      `json:"max_length" required:"true"`
}

// WorkflowDispatch is a dispatched workflow. GitHub reports the run only
// when it has started, so RunID and RunURL may be empty.
type WorkflowDispatch struct {
	WorkflowURL string `json:"workflow_url" required:"true"`
	RunID       int64  `json:"run_id,omitempty"`
	RunURL      string `json:"run_url,omitempty"`
}

type WorkflowRun struct {
	RunID      int64  `json:"run_id" required:"true"`
	Status     string `json:"status" required:"true"`
	Conclusion string `json:"conclusion" required:"true"`
	HTMLURL    string `json:"html_url" required:"true"`
}
