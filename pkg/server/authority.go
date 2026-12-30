package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/ethpandaops/panda/modules/clickhouse"
	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

type principalKind int

const (
	principalOperator principalKind = iota + 1
	principalConnection
	principalPerson
)

type authority struct {
	kind      principalKind
	principal string
	grantID   string
	grant     grant.Permissions
	proxy     proxyAccess
	clusters  *clusterAccess
	limits    config.ServerLimits
	record    func(ctx context.Context, operation string, failed, denied bool)
}

type proxyAccess struct {
	ownCredentials bool
	delegate       func(ctx context.Context, audience string) (http.Header, error)
	audiences      map[string]string
	signedIn       func() bool
}

func (p proxyAccess) ready() bool {
	return p.signedIn != nil && p.signedIn()
}

type authorityKey struct{}

func withAuthority(ctx context.Context, a *authority) context.Context {
	return context.WithValue(ctx, authorityKey{}, a)
}

func authorityFrom(ctx context.Context) (*authority, bool) {
	a, ok := ctx.Value(authorityKey{}).(*authority)

	return a, ok && a != nil
}

func connectionFrom(ctx context.Context) (*authority, bool) {
	a, ok := authorityFrom(ctx)

	return a, ok && a.kind == principalConnection
}

func carryAuthority(dst, src context.Context) context.Context {
	if a, ok := authorityFrom(src); ok {
		return withAuthority(dst, a)
	}

	return dst
}

func (s *service) operatorAuthority() *authority {
	return &authority{kind: principalOperator, proxy: proxyAccess{ownCredentials: true, signedIn: s.credentialsSignedIn}, limits: s.cfg.Limits}
}

func (s *service) credentialsSignedIn() bool {
	return s.credentials != nil && s.credentials.Status().Authenticated
}

func (s *service) connectionAuthority(conn *grant.Connection) *authority {
	return &authority{
		kind:      principalConnection,
		principal: conn.Principal,
		grantID:   conn.GrantID,
		grant:     conn.Permissions,
		proxy:     proxyAccess{delegate: conn.ProxyHeaders, audiences: s.delegationAudiences, signedIn: func() bool { return true }},
		clusters:  s.connectionClusters(conn),
		limits: config.ServerLimits{
			MCPResultBytes: max(s.cfg.Limits.MCPResultBytes, conn.Limits.MCPResultBytes),
			ResponseBytes:  max(s.cfg.Limits.ResponseBytes, conn.Limits.ResponseBytes),
		},
		record: conn.Record,
	}
}

func personAuthority(principal string) *authority {
	return &authority{kind: principalPerson, principal: principal}
}

func (a *authority) owner() string {
	if a == nil {
		return ""
	}

	return a.principal
}

func (a *authority) viewKey() string {
	switch a.kind {
	case principalOperator:
		return "operator"
	case principalConnection:
		perm, _ := json.Marshal(a.grant)

		return "grant:" + a.grantID + ":" + string(perm)
	default:
		return fmt.Sprintf("principal:%d:%s", a.kind, a.principal)
	}
}

func (a *authority) hasFeature(name string) bool {
	return a.kind == principalOperator || (a.kind == principalConnection && a.grant.Feature(name))
}

func (a *authority) canTrigger() bool {
	return a.kind == principalOperator || (a.kind == principalConnection && a.grant.Actions())
}

func (a *authority) audience(proxyURL string) (string, error) {
	switch {
	case a.proxy.ownCredentials:
		return "", nil
	case a.proxy.delegate == nil:
		return "", errNoProxyAccess
	}

	audience := a.proxy.audiences[strings.TrimRight(proxyURL, "/")]
	if audience == "" {
		return "", errProxyRefusesAgents
	}

	return audience, nil
}

func (a *authority) reaches(proxyURL string) bool {
	_, err := a.audience(proxyURL)

	return err == nil
}

var (
	errNoAuthority        = errors.New("this request carries no authority to act")
	errNoProxyAccess      = errors.New("this request may not reach a proxy")
	errProxyRefusesAgents = errors.New("this proxy does not accept agents")
)

func (a *authority) queryRefusal(typ, name string) string {
	switch {
	case a.kind == principalOperator:
		return ""
	case a.kind != principalConnection:
		return "this request may not query datasources"
	case typ == "devnet" && name == handlers.DevnetTokenRoute:
		return "devnet tokens are minted only for the person operating panda, never for an agent connection"
	case typ == "devnet":
		if a.grant.Feature(name) {
			return ""
		}

		return fmt.Sprintf("this connection may not use %s; %s", name, askYourPerson)
	case a.grant.Datasource(typ + "/" + name):
		return ""
	}

	return fmt.Sprintf("this connection may not query %s datasource %q; it may query %s. To use another, %s",
		typ, name, orNone(a.grant.DatasourcesOfType(typ)), askYourPerson)
}

func (a *authority) mayListResource(uri string) bool {
	if !strings.HasPrefix(uri, "clickhouse://") {
		return true
	}

	return a != nil && (a.kind == principalOperator ||
		a.kind == principalConnection && a.grant.DatasourceOfType("clickhouse"))
}

func requestedWorkflow(args map[string]any) string {
	var req struct {
		Workflow string `json:"workflow"`
	}

	if data, err := json.Marshal(args); err == nil {
		_ = json.Unmarshal(data, &req)
	}

	return req.Workflow
}

const askYourPerson = "ask your person to allow it on their connections page"

func (a *authority) offers(def operations.Definition) bool {
	switch {
	case def.Needs.Kind == operations.RequiresClusters:
		return a.clusters != nil
	case a.kind == principalOperator:
		return true
	case a.kind != principalConnection || !def.Agent || def.Operator:
		return false
	}

	p := a.grant

	switch needs := def.Needs; needs.Kind {
	case operations.RequiresNothing:
		return true
	case operations.RequiresDatasource:
		return p.DatasourceOfType(needs.Name)
	case operations.RequiresNodes:
		return p.NodeRead()
	case operations.RequiresWorkflow:
		return len(p.Workflows) > 0
	case operations.RequiresFeature:
		return p.Feature(needs.Name)
	default:
		return false
	}
}

// knows finds the catalog operation id, unless this caller may not learn that it
// exists.
func (a *authority) knows(id string) (operations.Definition, bool) {
	def, found := catalogOperation(id)
	if found && def.Needs.Kind == operations.RequiresClusters && (a == nil || !a.offers(def)) {
		return operations.Definition{}, false
	}

	return def, found
}

func (a *authority) refusal(def operations.Definition, args map[string]any) (int, string) {
	switch {
	case a.kind == principalOperator:
		return 0, ""
	case a.kind != principalConnection:
		return http.StatusForbidden, "only the person running this panda server may run operations here"
	case def.Operator:
		return http.StatusForbidden, fmt.Sprintf("%s runs only for the person operating this panda server", def.ID)
	case !def.Agent, def.Needs.Kind == operations.RequiresClusters && !a.offers(def):
		return http.StatusNotFound, fmt.Sprintf("unknown operation %q; use search to find operations", def.ID)
	}

	p, needs := a.grant, def.Needs

	if !a.offers(def) {
		switch needs.Kind {
		case operations.RequiresDatasource:
			return http.StatusForbidden, fmt.Sprintf("this connection may not query %s datasources; %s", needs.Name, askYourPerson)
		case operations.RequiresNodes:
			return http.StatusForbidden, "this connection may not read Ethereum nodes; " + askYourPerson
		case operations.RequiresWorkflow:
			return http.StatusForbidden, "this connection may not use workflows; " + askYourPerson
		default:
			return http.StatusForbidden, fmt.Sprintf("this connection may not use %s; %s", needs.Name, askYourPerson)
		}
	}

	var typ, name string

	switch {
	case def.ID == operations.ResourcesRead.ID:
		typ = "clickhouse"
		name, _ = clickhouse.SchemaDatasource(strings.TrimSpace(stringArg(args, "uri")))
	case needs.Kind == operations.RequiresDatasource:
		typ, name = needs.Name, stringArg(args, "datasource")
	case needs.Kind == operations.RequiresWorkflow:
		if workflow := requestedWorkflow(args); workflow != "" && !p.Workflow(workflow) {
			return http.StatusForbidden, fmt.Sprintf("this connection may not use workflow %q; it may use %s. To use another, %s",
				workflow, orNone(p.Workflows), askYourPerson)
		}
	}

	if name != "" {
		if reason := a.queryRefusal(typ, name); reason != "" {
			return http.StatusForbidden, reason
		}
	}

	return 0, ""
}
