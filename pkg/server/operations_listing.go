package server

type listItem struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	URL         string         `json:"url"`
	Type        string         `json:"type"`
	Extra       map[string]any `json:"extra,omitempty"`
}
