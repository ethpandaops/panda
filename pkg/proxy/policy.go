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
// per entry in the token's groups claim. Datasources and compute backends
// with variants expose one resource per variant, with id
// "<kind>/<name>#<variant name, or index when unnamed>". Workflows are keyed
// by their github.workflows id.
const PolicySchema = `
entity Group;
entity User in [Group] { username: String };
entity ServiceAccount in [Group] { username: String };
entity Datasource { kind: String, name: String, variant?: String };
entity Compute { name: String };
entity Feature;
entity Workflow { repository: String, workflow: String };

action query appliesTo { principal: [User, ServiceAccount], resource: [Datasource], context: {} };
action use appliesTo { principal: [User, ServiceAccount], resource: [Compute, Feature], context: {} };
action dispatch appliesTo { principal: [User, ServiceAccount], resource: [Workflow], context: {} };
action read appliesTo { principal: [User, ServiceAccount], resource: [Workflow], context: {} };
`

const (
	entityGroup      types.EntityType = "Group"
	entityUser       types.EntityType = "User"
	entityService    types.EntityType = "ServiceAccount"
	entityDatasource types.EntityType = "Datasource"
	entityCompute    types.EntityType = "Compute"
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

func computeEntity(name string) types.Entity {
	return types.Entity{
		UID:        types.NewEntityUID(entityCompute, types.String(name)),
		Attributes: types.NewRecord(types.RecordMap{"name": types.String(name)}),
	}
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
