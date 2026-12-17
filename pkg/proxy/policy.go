package proxy

import (
	"errors"
	"fmt"
	"strings"

	"github.com/cedar-policy/cedar-go"
	cedarast "github.com/cedar-policy/cedar-go/ast"
	"github.com/cedar-policy/cedar-go/types"
	xast "github.com/cedar-policy/cedar-go/x/exp/ast"
	"github.com/cedar-policy/cedar-go/x/exp/schema"
	"github.com/cedar-policy/cedar-go/x/exp/schema/validate"
)

// PolicySchema is the Cedar schema that authorization policies are validated
// against. The principal is the identity the token's issuer asserted: a User
// or ServiceAccount keyed by its principal_id, or, when the issuer asserts
// none, a User keyed by "<issuer>#<subject>". Either is a member of a Group
// per entry in the token's groups claim. Datasources
// with variants expose one resource per variant, with id
// "<kind>/<name>#<variant name, or index when unnamed>". Workflows are keyed
// by their github.workflows id. The context says whether the request is
// delegated to an agent, what the person granted it (allData, datasources,
// workflows and features; empty when not delegated), and whether it is an
// Ethereum node request that only reads (nodeRead). A granted datasource
// covers all of its variants.
const PolicySchema = `
entity Group;
entity User in [Group] { username: String };
entity ServiceAccount in [Group] { username: String };
entity Datasource { kind: String, name: String, variant?: String };
entity Feature;
entity Workflow { repository: String, workflow: String };

type RequestContext = {
  delegated: Bool,
  allData: Bool,
  datasources: Set<Datasource>,
  workflows: Set<Workflow>,
  features: Set<Feature>,
  nodeRead: Bool
};

action query appliesTo { principal: [User, ServiceAccount], resource: [Datasource], context: RequestContext };
action use appliesTo { principal: [User, ServiceAccount], resource: [Feature], context: RequestContext };
action dispatch appliesTo { principal: [User, ServiceAccount], resource: [Workflow], context: RequestContext };
action read appliesTo { principal: [User, ServiceAccount], resource: [Workflow], context: RequestContext };
`

// Features a person can grant an agent in DelegatedPermissions.Features.
const (
	FeatureEthNode = "ethnode"
	FeatureFaucet  = "faucet"
	FeatureUploads = "uploads"
)

// FeatureDevnetToken is minting the caller's own devnet authenticatoor token
// on POST /devnet/token/{label}. No agent acting for a person may use it.
const FeatureDevnetToken = "devnet-token"

const builtinPolicyPrefix = "panda:"

const delegationPolicy = `
@id("panda:delegation")
forbid (principal, action, resource)
when { context.delegated }
unless {
  (action == Action::"query" && resource is Datasource &&
    (context.allData || context.datasources.contains(resource))) ||
  ((action == Action::"read" || action == Action::"dispatch") && resource is Workflow &&
    context.workflows.contains(resource)) ||
  (action == Action::"use" && resource == Feature::"ethnode" && context.nodeRead &&
    (context.allData || context.features.contains(Feature::"ethnode"))) ||
  (action == Action::"use" && (resource == Feature::"faucet" || resource == Feature::"uploads") &&
    context.features.contains(resource))
};
`

const (
	entityGroup      types.EntityType = "Group"
	entityUser       types.EntityType = "User"
	entityService    types.EntityType = "ServiceAccount"
	entityDatasource types.EntityType = "Datasource"
	entityFeature    types.EntityType = "Feature"
	entityWorkflow   types.EntityType = "Workflow"
	entityAction     types.EntityType = "Action"

	idAnnotation types.AnnotationKey = "id"

	allowedOrgsPolicyPrefix = "allowed_orgs:"
)

var (
	actionQuery = types.NewEntityUID(entityAction, "query")
	actionUse   = types.NewEntityUID(entityAction, "use")
)

var policyValidator = func() *validate.Validator {
	var s schema.Schema
	if err := s.UnmarshalCedar([]byte(PolicySchema)); err != nil {
		panic(fmt.Sprintf("parsing policy schema: %v", err))
	}

	resolved, err := s.Resolve()
	if err != nil {
		panic(fmt.Sprintf("resolving policy schema: %v", err))
	}

	return validate.New(resolved)
}()

// ParsePolicies parses Cedar policy text and validates it against
// PolicySchema. A policy's ID is its @id annotation when present, otherwise
// "policy<N>" by position.
func ParsePolicies(text string) (*cedar.PolicySet, error) {
	parsed, err := cedar.NewPolicySetFromBytes("authorization.policies", []byte(text))
	if err != nil {
		return nil, err
	}

	policies := cedar.NewPolicySet()

	var errs []error

	for positionalID, policy := range parsed.All() {
		id := positionalID
		if annotated, ok := policy.Annotations()[idAnnotation]; ok {
			id = cedar.PolicyID(annotated)
		}

		if strings.HasPrefix(string(id), allowedOrgsPolicyPrefix) {
			errs = append(errs, fmt.Errorf("policy id %q: the %q prefix is reserved for allowed_orgs", id, allowedOrgsPolicyPrefix))
		}

		if strings.HasPrefix(string(id), builtinPolicyPrefix) {
			errs = append(errs, fmt.Errorf("policy id %q: the %q prefix is reserved for built-in policies", id, builtinPolicyPrefix))
		}

		if err := policyValidator.Policy(string(id), (*xast.Policy)(policy.AST())); err != nil {
			errs = append(errs, fmt.Errorf("policy %s: %w", id, err))
		}

		if !policies.Add(id, policy) {
			errs = append(errs, fmt.Errorf("duplicate policy id %q", id))
		}
	}

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	return policies, nil
}

func addDelegationPolicies(policies *cedar.PolicySet) {
	builtin, err := cedar.NewPolicySetFromBytes("builtin", []byte(delegationPolicy))
	if err != nil {
		panic(fmt.Sprintf("parsing built-in policies: %v", err))
	}

	for _, policy := range builtin.All() {
		policies.Add(cedar.PolicyID(policy.Annotations()[idAnnotation]), policy)
	}
}

func requestContext(delegation *delegationContext, nodeRead bool) types.Record {
	if delegation == nil {
		delegation = &delegationContext{}
	}

	return types.NewRecord(types.RecordMap{
		"delegated":   types.Boolean(delegation.delegated),
		"allData":     types.Boolean(delegation.allData),
		"datasources": entitySet(delegation.datasources),
		"workflows":   entitySet(delegation.workflows),
		"features":    entitySet(delegation.features),
		"nodeRead":    types.Boolean(nodeRead),
	})
}

type delegationContext struct {
	delegated   bool
	allData     bool
	datasources []types.EntityUID
	workflows   []types.EntityUID
	features    []types.EntityUID
}

func entitySet(uids []types.EntityUID) types.Set {
	values := make([]types.Value, 0, len(uids))
	for _, uid := range uids {
		values = append(values, uid)
	}

	return types.NewSet(values...)
}

func principalEntity(user *AuthUser) types.Entity {
	parents := make([]types.EntityUID, 0, len(user.Groups))
	for _, group := range user.Groups {
		parents = append(parents, types.NewEntityUID(entityGroup, types.String(group)))
	}

	entityType, id := entityUser, user.Issuer+"#"+user.Subject

	switch user.PrincipalType {
	case PrincipalTypeUser:
		id = user.PrincipalID
	case PrincipalTypeService:
		entityType, id = entityService, user.PrincipalID
	}

	return types.Entity{
		UID:        types.NewEntityUID(entityType, types.String(id)),
		Parents:    types.NewEntityUIDSet(parents...),
		Attributes: types.NewRecord(types.RecordMap{"username": types.String(user.Username)}),
	}
}

func datasourceEntity(kind, name, variant string) types.Entity {
	id := kind + "/" + name
	attrs := types.RecordMap{"kind": types.String(kind), "name": types.String(name)}

	if variant != "" {
		id += "#" + variant
		attrs["variant"] = types.String(variant)
	}

	return types.Entity{UID: types.NewEntityUID(entityDatasource, types.String(id)), Attributes: types.NewRecord(attrs)}
}

func workflowEntity(id, repository, file string) types.Entity {
	return types.Entity{
		UID: types.NewEntityUID(entityWorkflow, types.String(id)),
		Attributes: types.NewRecord(types.RecordMap{
			"repository": types.String(repository),
			"workflow":   types.String(file),
		}),
	}
}

func featureEntity(name string) types.Entity {
	return types.Entity{UID: types.NewEntityUID(entityFeature, types.String(name))}
}

func addAllowedOrgsPolicies(policies *cedar.PolicySet, action, resource types.EntityUID, allowedOrgs []string) {
	for _, org := range allowedOrgs {
		id := allowedOrgsPolicyPrefix + resource.String() + ":" + org

		policy := cedarast.Permit().ActionEq(action).ResourceEq(resource)
		if org != AllowAllAuthenticated {
			policy = policy.PrincipalIn(types.NewEntityUID(entityGroup, types.String(org)))
		}

		policy = policy.Annotate(idAnnotation, types.String(id))

		policies.Add(cedar.PolicyID(id), cedar.NewPolicyFromAST(policy))
	}
}

type requestEntities struct {
	static    types.EntityMap
	principal types.Entity
}

func (e requestEntities) Get(uid types.EntityUID) (types.Entity, bool) {
	if uid == e.principal.UID {
		return e.principal, true
	}

	entity, ok := e.static[uid]

	return entity, ok
}
