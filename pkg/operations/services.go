package operations

type ServiceNetworkArgs struct {
	Network string `json:"network" required:"true" description:"Network name, e.g. mainnet, hoodi, or a devnet"`
}

// ServiceNetworks lists the networks that run a service, such as Dora, with
// the service's base URL on each, sorted by name.
type ServiceNetworks struct {
	Networks []ServiceNetwork `json:"networks"`
}

type ServiceNetwork struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Link is a URL to open in a browser or download from.
type Link struct {
	URL string `json:"url"`
}
