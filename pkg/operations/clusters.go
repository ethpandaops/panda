package operations

type KubectlArgs struct {
	Cluster        string   `json:"cluster" required:"true" description:"Cluster name"`
	Command        []string `json:"command" required:"true" description:"kubectl's arguments, one per item, starting with the kubectl command: [\"get\", \"pods\", \"-n\", \"default\"], or for exec [\"exec\", \"-n\", \"default\", \"POD\", \"--\", \"ls\", \"/\"]. No shell reads them, so pipes need sh -c inside exec. Flags that read files, follow or watch are refused"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty" description:"How long the command may run, up to 90; default 30"`
}

type SSHRunArgs struct {
	Cluster        string `json:"cluster" required:"true" description:"Name of the cluster or group of servers the host is in"`
	Host           string `json:"host" required:"true" description:"The server's own host name"`
	Command        string `json:"command" required:"true" description:"Shell command to run"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" description:"How long to wait for the command, up to 90; default 30"`
}

// CommandOutput is how a command ended and what it printed. ExitCode is -1 when
// it timed out. Truncated means that only the first part of the output is here.
type CommandOutput struct {
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	TimedOut  bool   `json:"timed_out,omitempty"`
	RanAs     string `json:"ran_as"`
}
