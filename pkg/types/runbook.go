package types

type Runbook struct {
	Name          string   `yaml:"name" json:"name"`
	Description   string   `yaml:"description" json:"description"`
	Tags          []string `yaml:"tags,omitempty" json:"tags,omitempty"`
	Triggers      []string `yaml:"triggers,omitempty" json:"triggers,omitempty"`
	Prerequisites []string `yaml:"prerequisites,omitempty" json:"prerequisites,omitempty"`
	Content       string   `yaml:"-" json:"content"`
	FilePath      string   `yaml:"-" json:"file_path"`
}
