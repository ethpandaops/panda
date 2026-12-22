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
	Workflows []Workflow `json:"workflows"`
}

type Workflow struct {
	ID          string          `json:"id"`
	Description string          `json:"description,omitempty"`
	Repository  string          `json:"repository"`
	Workflow    string          `json:"workflow"`
	Ref         string          `json:"ref"`
	Inputs      []WorkflowInput `json:"inputs,omitzero"`
}

// WorkflowInput is one input a workflow accepts. Value is set when the proxy
// fixes the input; Enum, Pattern or Format constrain the others.
type WorkflowInput struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Value       *string  `json:"value,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
	Format      string   `json:"format,omitempty"`
	MaxLength   int      `json:"max_length"`
}

// WorkflowDispatch is a dispatched workflow. GitHub reports the run only
// when it has started, so RunID and RunURL may be empty.
type WorkflowDispatch struct {
	WorkflowURL string `json:"workflow_url"`
	RunID       int64  `json:"run_id,omitempty"`
	RunURL      string `json:"run_url,omitempty"`
}

type WorkflowRun struct {
	RunID      int64  `json:"run_id"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HTMLURL    string `json:"html_url"`
}
