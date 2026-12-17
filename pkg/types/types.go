package types

type DatasourceInfo struct {
	Type        string            `json:"type"`
	Name        string            `json:"name"`
	ProxyName   string            `json:"proxy_name,omitempty"`
	Description string            `json:"description,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	// Contents declares the datasets stored in this datasource. It is authored
	// by the proxy owner and passed through opaquely: the proxy never interprets
	// Params or Notes. A datasource may hold multiple datasets (and the same
	// dataset may appear more than once, e.g. in different databases).
	Contents []DatasetBinding `json:"contents,omitempty"`
}

type DatasetBinding struct {
	Dataset string            `json:"dataset" yaml:"dataset"`
	Params  map[string]string `json:"params,omitempty" yaml:"params,omitempty"`
	Notes   string            `json:"notes,omitempty" yaml:"notes,omitempty"`
}

type ExampleCategory struct {
	Name        string    `json:"name" yaml:"name"`
	Description string    `json:"description" yaml:"description"`
	Examples    []Example `json:"examples" yaml:"examples"`
}

type Example struct {
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description" yaml:"description"`
	Query       string `json:"query" yaml:"query"`
	Target      string `json:"target" yaml:"target"`
	// Dataset is the knowledge pack the example ships in (e.g. xatu-raw). It is
	// stamped by the datasets module at load time, never authored in YAML.
	Dataset string `json:"dataset,omitempty" yaml:"-"`
}
