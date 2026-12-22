package types

type ConsensusSpec struct {
	Fork    string `json:"fork"`
	Topic   string `json:"topic"`
	Title   string `json:"title"`
	Content string `json:"content,omitempty"`
	URL     string `json:"url"`
}

type SpecConstant struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Fork  string `json:"fork"`
}
