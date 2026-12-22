// Package grant describes who a request acts for once an authenticator has
// verified it: a connection a person approved, with the permissions they
// granted it, or a signed-in person. Authenticators put these on the request
// context; the server reads them without knowing which authenticator ran.
package grant

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/ethpandaops/panda/pkg/proxy"
)

// FeatureClusters is running kubectl and SSH commands as the person's agent. The
// server's identity provider grants it, not a proxy.
const FeatureClusters = "clusters"

// Permissions are what a person granted a connection. Datasources are
// "<type>/<name>" ids, Workflows are workflow ids and Features are
// proxy.FeatureEthNode, proxy.FeatureFaucet, proxy.FeatureUploads and
// FeatureClusters.
// AllData covers every datasource and read-only node requests.
type Permissions struct {
	AllData     bool     `json:"all_data"`
	Datasources []string `json:"datasources"`
	Workflows   []string `json:"workflows"`
	Features    []string `json:"features"`
}

// Datasource reports whether the connection may query the datasource with
// this "<type>/<name>" id.
func (p Permissions) Datasource(id string) bool {
	return p.AllData || slices.Contains(p.Datasources, id)
}

// DatasourceOfType reports whether the connection may query any datasource
// of this type.
func (p Permissions) DatasourceOfType(typ string) bool {
	return p.AllData || slices.ContainsFunc(p.Datasources, func(id string) bool { return strings.HasPrefix(id, typ+"/") })
}

// DatasourcesOfType lists the names of the granted datasources of this type.
// It is empty when AllData covers them all.
func (p Permissions) DatasourcesOfType(typ string) []string {
	var names []string

	for _, id := range p.Datasources {
		if name, ok := strings.CutPrefix(id, typ+"/"); ok {
			names = append(names, name)
		}
	}

	return names
}

// Workflow reports whether the connection may start and follow the workflow.
func (p Permissions) Workflow(id string) bool {
	return slices.Contains(p.Workflows, id)
}

// Feature reports whether the connection was granted the feature.
func (p Permissions) Feature(name string) bool {
	return slices.Contains(p.Features, name)
}

// NodeRead reports whether the connection may make read-only Ethereum node
// requests.
func (p Permissions) NodeRead() bool {
	return p.AllData || p.Feature(proxy.FeatureEthNode)
}

// Actions reports whether the connection may do anything with side effects:
// start a workflow, use the faucet, publish uploads or reach clusters.
func (p Permissions) Actions() bool {
	return len(p.Workflows) > 0 || p.Feature(proxy.FeatureFaucet) || p.Feature(proxy.FeatureUploads) || p.Feature(FeatureClusters)
}

// Empty reports whether the permissions grant nothing.
func (p Permissions) Empty() bool {
	return !p.AllData && len(p.Datasources) == 0 && len(p.Workflows) == 0 && len(p.Features) == 0
}

// Normalized returns the permissions with empty lists instead of nil ones.
func (p Permissions) Normalized() Permissions {
	p.Datasources = nonNil(p.Datasources)
	p.Workflows = nonNil(p.Workflows)
	p.Features = nonNil(p.Features)

	return p
}

func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}

	return values
}

// Connection is a connection a person approved, as its authenticator verified
// it for one request.
type Connection struct {
	Principal   string      `json:"principal"`
	Username    string      `json:"username"`
	GrantID     string      `json:"grant_id"`
	Permissions Permissions `json:"permissions"`

	// ProxyHeaders authenticate a request to the proxy that expects audience
	// as the person, delegated to this connection. They fail once the
	// connection is revoked or expired.
	ProxyHeaders func(ctx context.Context, audience string) (http.Header, error) `json:"-"`
	// ClusterToken returns a new token for audience, a cluster or an SSH CA, that
	// names the person's agent on this connection. It fails with a
	// SignInRequired when the person hasn't approved cluster access lately.
	ClusterToken func(ctx context.Context, audience string) (string, error) `json:"-"`
	// Record counts one call of operation on this connection.
	Record func(ctx context.Context, operation string, failed, denied bool) `json:"-"`
}

// SignInRequired says that the person must approve something at URL first.
type SignInRequired struct{ URL string }

func (e *SignInRequired) Error() string {
	return "your person needs to approve cluster access for this connection, which lasts up to 8 hours. " +
		"Ask them to open " + e.URL + " and then run this again"
}

type connectionKey struct{}

type personKey struct{}

// WithConnection returns ctx acting through conn.
func WithConnection(ctx context.Context, conn *Connection) context.Context {
	return context.WithValue(ctx, connectionKey{}, conn)
}

// ConnectionFrom returns the connection an authenticator put on ctx.
func ConnectionFrom(ctx context.Context) (*Connection, bool) {
	conn, ok := ctx.Value(connectionKey{}).(*Connection)

	return conn, ok && conn != nil
}

// WithPerson returns ctx acting for the signed-in person principal.
func WithPerson(ctx context.Context, principal string) context.Context {
	return context.WithValue(ctx, personKey{}, principal)
}

// PersonFrom returns the signed-in person an authenticator put on ctx.
func PersonFrom(ctx context.Context) (string, bool) {
	principal, ok := ctx.Value(personKey{}).(string)

	return principal, ok && principal != ""
}
