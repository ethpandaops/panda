package operations

import "time"

type DevnetListNetworksArgs struct{}

// DevnetNetworks lists the active devnets that run spamoor, assertoor or
// upgradoor, sorted by name.
type DevnetNetworks struct {
	Networks []DevnetNetwork `json:"networks"`
}

// DevnetNetwork is one devnet and its services, keyed by service name.
// Relayed means the proxy relays the service for the caller, so its writes
// can succeed; otherwise only its public reads do.
type DevnetNetwork struct {
	Name     string                   `json:"name"`
	Services map[string]DevnetService `json:"services"`
}

type DevnetService struct {
	URL     string `json:"url"`
	Relayed bool   `json:"relayed"`
}

type DevnetRequestArgs struct {
	Network string         `json:"network" required:"true" description:"Devnet name from devnet.list_networks"`
	Service string         `json:"service" required:"true" description:"spamoor, assertoor or upgradoor"`
	Method  string         `json:"method,omitempty" description:"GET (the default), POST, PUT, PATCH or DELETE"`
	Path    string         `json:"path" required:"true" passthrough:"path" description:"The service's own API path, starting with /api/, without a query string"`
	Query   map[string]any `json:"query,omitempty" description:"Query parameters"`
	Body    any            `json:"body,omitempty" description:"JSON request body"`
}

type DevnetTokenArgs struct {
	Network string `json:"network" required:"true" description:"Active devnet name"`
}

// MintedDevnetToken is a bearer token a devnet's authenticatoor minted for the
// caller. It works on that devnet only, until ExpiresAt.
type MintedDevnetToken struct {
	Network   string    `json:"network"`
	Token     string    `json:"token"`
	User      string    `json:"user"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Credential marks MintedDevnetToken as a credential, which no cache may store.
func (MintedDevnetToken) Credential() {}
