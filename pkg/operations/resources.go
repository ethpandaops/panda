package operations

type ResourcesReadArgs struct {
	URI string `json:"uri" required:"true" description:"Resource URI from resources.list"`
}

// Resources lists the docs resources.read can read: fixed URIs, and URI
// templates whose parameters name a datasource, table or other target.
type Resources struct {
	Resources []Resource         `json:"resources" required:"true"`
	Templates []ResourceTemplate `json:"templates,omitempty"`
}

type Resource struct {
	URI         string `json:"uri" required:"true"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mime_type,omitempty"`
}

type ResourceTemplate struct {
	URITemplate string `json:"uri_template" required:"true"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mime_type,omitempty"`
}
