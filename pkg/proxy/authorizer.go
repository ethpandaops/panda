package proxy

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/cedar-policy/cedar-go"
	"github.com/cedar-policy/cedar-go/types"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/auth"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
	ptypes "github.com/ethpandaops/panda/pkg/types"
)

// AllowAllAuthenticated is the allowed_orgs entry that grants access to every
// authenticated user, including identities that carry no org group (e.g. Dex
// tokens with only org:team groups, or CI service accounts).
const AllowAllAuthenticated = "*"

// Authorizer decides every request with Cedar policies: the policies compiled
// from each datasource's and feature's allowed_orgs, plus the policies in
// authorization.policies.
//
// Authorization is default-deny for authenticated users: a datasource, variant
// or feature that no policy permits is unreachable, and a route type without a
// resource is denied. Requests without an authenticated user (auth mode
// "none") are not restricted.
type Authorizer struct {
	log logrus.FieldLogger
	// authRequired is true when the proxy runs with authentication. A request
	// without a user in its context is then denied rather than treated as
	// auth mode "none", so a missing or group-less identity never fails open.
	authRequired bool
	policies     *cedar.PolicySet
	entities     types.EntityMap
	resourceKeys map[types.EntityUID]string
	duplicates   []string
	rules        map[string][]datasourceVariantRule // "type:name" -> variants; "type" for type-level rules (ethnode, github, uploads, faucet)
	githubDenied http.Handler
}

type datasourceVariantRule struct {
	routeName   string
	action      types.EntityUID
	resource    types.EntityUID
	allowedOrgs []string
	metadata    map[string]string
	isVariant   bool // built from a variants[] entry (for startup warnings)
	variantName string
	policyOnly  bool
}

// AuthzDecision is the authorization outcome of one request, recorded in its
// audit entry.
type AuthzDecision struct {
	Principal string
	Action    string
	Resource  string
	Allowed   bool
	Policies  []string
}

type authzDecisionKey struct{}

func withAuthzDecision(ctx context.Context) (context.Context, *AuthzDecision) {
	decision := &AuthzDecision{}

	return context.WithValue(ctx, authzDecisionKey{}, decision), decision
}

// NewAuthorizer creates an Authorizer from the server config.
func NewAuthorizer(log logrus.FieldLogger, cfg ServerConfig) (*Authorizer, error) {
	a := &Authorizer{
		log:          log.WithField("component", "authorizer"),
		authRequired: cfg.Auth.Mode != AuthModeNone && cfg.Auth.Mode != "",
		entities:     types.EntityMap{},
		resourceKeys: map[types.EntityUID]string{},
		rules:        make(map[string][]datasourceVariantRule, len(cfg.ClickHouse)+len(cfg.Prometheus)+4),
	}

	policies, err := ParsePolicies(cfg.Authorization.Policies)
	if err != nil {
		return nil, fmt.Errorf("authorization.policies: %w", err)
	}

	addDelegationPolicies(policies)

	a.policies = policies

	for _, ds := range cfg.ClickHouse {
		a.addDatasourceRules("clickhouse", ds.Name, clickHouseVariantRules(ds))
	}

	for _, ds := range cfg.Prometheus {
		a.addDatasourceRules("prometheus", ds.Name, prometheusVariantRules(ds))
	}

	for _, ds := range cfg.Benchmarkoor {
		metadata := metadataValue("url", ds.URL)
		if ds.UIURL != "" {
			if metadata == nil {
				metadata = map[string]string{}
			}

			metadata["ui_url"] = ds.UIURL
		}

		a.addDatasourceRules("benchmarkoor", ds.Name, []datasourceVariantRule{{
			routeName:   ds.Name,
			allowedOrgs: append([]string(nil), ds.AllowedOrgs...),
			metadata:    metadata,
		}})
	}

	// Type-level feature rules. Built whenever the feature is configured so an
	// empty allowed_orgs denies rather than leaving the route without a rule.
	if cfg.EthNode != nil {
		a.addFeatureRule("ethnode", cfg.EthNode.AllowedOrgs)
	}

	if cfg.GitHub != nil {
		a.addFeatureRule("github", cfg.GitHub.AllowedOrgs)
	}

	if cfg.Uploads != nil {
		a.addFeatureRule("uploads", cfg.Uploads.AllowedOrgs)
	}

	// Each relayed devnet service is a feature (Feature::"spamoor"): the relay
	// writes as the caller, so it is not a read-only datasource, and it is not
	// delegable to agents.
	if cfg.DevnetServices != nil {
		for _, svc := range cfg.DevnetServices.Services {
			a.addRule(ruleKey("devnet", svc.Name), featureEntity(svc.Name), datasourceVariantRule{
				action:      actionUse,
				allowedOrgs: append([]string(nil), svc.AllowedOrgs...),
			})
		}

		if cfg.DevnetServices.Identity != nil {
			a.addRule(ruleKey("devnet", handlers.DevnetTokenRoute), featureEntity(FeatureDevnetToken), datasourceVariantRule{
				action:     actionUse,
				policyOnly: true,
			})
		}
	}

	if cfg.GitHub != nil {
		for _, workflow := range cfg.GitHub.Workflows {
			entity := workflowEntity(workflow.ID, workflow.Repository, workflow.Workflow)
			a.entities[entity.UID] = entity
		}
	}

	// The faucet route is also served on the ethnode credential when the faucet
	// block is omitted; it still needs faucet.allowed_orgs to be reachable.
	if cfg.ToFaucetHandlerConfig() != nil {
		var allowedOrgs []string
		if cfg.Faucet != nil {
			allowedOrgs = cfg.Faucet.AllowedOrgs
		}

		a.addFeatureRule("faucet", allowedOrgs)
	}

	if len(a.duplicates) > 0 {
		return nil, fmt.Errorf("authorization resources are not unique (rename the datasource or variant): %s", strings.Join(a.duplicates, ", "))
	}

	// Without authentication there is no user to authorize, so empty
	// allowed_orgs only makes something unreachable in authenticated modes.
	// With authorization.policies set, access is expected to come from them.
	if a.authRequired && strings.TrimSpace(cfg.Authorization.Policies) == "" {
		a.warnUnreachable()
	}

	return a, nil
}

func (a *Authorizer) addDatasourceRules(kind, name string, variants []datasourceVariantRule) {
	// A later definition of the same datasource replaces the earlier one.
	for _, previous := range a.rules[ruleKey(kind, name)] {
		delete(a.entities, previous.resource)
		delete(a.resourceKeys, previous.resource)

		for _, org := range previous.allowedOrgs {
			a.policies.Remove(cedar.PolicyID(allowedOrgsPolicyPrefix + previous.resource.String() + ":" + org))
		}
	}

	delete(a.rules, ruleKey(kind, name))

	// A delegation grant names the datasource as Datasource::"<kind>/<name>"
	// (delegationContext), so that id must not be another datasource's
	// resource either, even when this datasource has variants.
	a.claimResource(ruleKey(kind, name), datasourceEntity(kind, name, "").UID)

	for i, variant := range variants {
		variantID := ""
		if variant.isVariant {
			variantID = variant.variantName
			if variantID == "" {
				variantID = strconv.Itoa(i)
			}
		}

		variant.action = actionQuery
		a.addRule(ruleKey(kind, name), datasourceEntity(kind, name, variantID), variant)
	}
}

func (a *Authorizer) addFeatureRule(name string, allowedOrgs []string) {
	a.addRule(ruleKey(name, ""), featureEntity(name), datasourceVariantRule{
		action:      actionUse,
		allowedOrgs: append([]string(nil), allowedOrgs...),
	})
}

func (a *Authorizer) addRule(key string, resource types.Entity, rule datasourceVariantRule) {
	a.claimResource(key, resource.UID)

	rule.resource = resource.UID
	a.entities[resource.UID] = resource
	a.rules[key] = append(a.rules[key], rule)

	addAllowedOrgsPolicies(a.policies, rule.action, rule.resource, rule.allowedOrgs)
}

// claimResource records that the rule key owns the resource id, and the id as
// a duplicate when another rule key already owns it.
func (a *Authorizer) claimResource(key string, uid types.EntityUID) {
	if owner, exists := a.resourceKeys[uid]; exists && owner != key {
		a.duplicates = append(a.duplicates, uid.String())
	}

	a.resourceKeys[uid] = key
}

// warnUnreachable logs every rule (datasource, variant or feature) whose
// allowed_orgs list is empty, since only authorization.policies can reach it.
func (a *Authorizer) warnUnreachable() {
	keys := make([]string, 0, len(a.rules))
	for key := range a.rules {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	for _, key := range keys {
		variants := a.rules[key]
		for i, variant := range variants {
			if len(variant.allowedOrgs) > 0 || variant.policyOnly {
				continue
			}

			entry := a.log.WithFields(logrus.Fields{"rule": key, "resource": variant.resource.String()})
			if variant.isVariant {
				entry = entry.WithField("variant", i)
			}

			entry.Warn(`allowed_orgs is empty: unreachable by authenticated users unless authorization.policies permits it (use "*" to allow every authenticated user)`)
		}
	}
}

// Middleware returns an HTTP middleware that checks datasource access.
func (a *Authorizer) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			dsType := extractDatasourceType(r.URL.Path)
			dsName := r.Header.Get(handlers.DatasourceHeader)

			// The devnet handler routes on the first path segment (a service,
			// or the token route), so the rule keys on the same value: a
			// header naming an allowed service must not unlock another one.
			if dsType == "devnet" {
				dsName = handlers.DevnetRoute(r.URL.Path)
			}

			if _, hasUser := a.requestCaller(r.Context()); hasUser && dsType == "ethnode" {
				var nodeRead bool
				if r, nodeRead = classifyNodeRequest(r); nodeRead {
					r = r.WithContext(withNodeRead(r.Context()))
				}
			}

			routeName, ok := a.routeName(r.Context(), dsType, dsName)
			if !ok && dsType == "github" && a.githubDenied != nil {
				a.githubDenied.ServeHTTP(w, r)

				return
			}

			if !ok {
				http.Error(w, "forbidden: insufficient org membership for this datasource", http.StatusForbidden)

				return
			}

			if routeName != "" {
				r = r.WithContext(handlers.WithDatasourceRoute(r.Context(), routeName))
			}

			next.ServeHTTP(w, r)
		})
	}
}

// FilterDatasources returns a copy of the response with only the datasources
// the authenticated user is allowed to access.
func (a *Authorizer) FilterDatasources(ctx context.Context, resp DatasourcesResponse) DatasourcesResponse {
	caller, hasUser := a.requestCaller(ctx)
	if !hasUser {
		if a.authRequired {
			return DatasourcesResponse{}
		}

		resp.DevnetInfo = slices.DeleteFunc(slices.Clone(resp.DevnetInfo), func(info ptypes.DatasourceInfo) bool {
			return info.Name == handlers.DevnetTokenRoute
		})

		return resp // no auth → return everything else
	}

	nodeReader, _ := a.requestCaller(withNodeRead(ctx))
	_, ethNodeAllowed := a.matchingVariant(nodeReader, ruleKey("ethnode", ""), nil)

	filtered := DatasourcesResponse{
		EthNodeAvailable:   resp.EthNodeAvailable && ethNodeAllowed,
		EmbeddingAvailable: resp.EmbeddingAvailable,
		EmbeddingModel:     resp.EmbeddingModel,
	}

	filtered.ClickHouseInfo = a.filterDatasourceList(caller, "clickhouse", resp.ClickHouseInfo)
	filtered.PrometheusInfo = a.filterDatasourceList(caller, "prometheus", resp.PrometheusInfo)
	filtered.BenchmarkoorInfo = a.filterDatasourceList(caller, "benchmarkoor", resp.BenchmarkoorInfo)

	for _, info := range resp.DevnetInfo {
		if _, ok := a.matchingVariant(caller, ruleKey("devnet", info.Name), nil); ok {
			filtered.DevnetInfo = append(filtered.DevnetInfo, info)
		}
	}

	return filtered
}

func (a *Authorizer) filterDatasourceList(caller *cedarCaller, dsType string, infos []ptypes.DatasourceInfo) []ptypes.DatasourceInfo {
	if len(infos) == 0 {
		return nil
	}

	filtered := make([]ptypes.DatasourceInfo, 0, len(infos))

	for _, info := range infos {
		variant, ok := a.matchingVariant(caller, ruleKey(dsType, info.Name), nil)
		if !ok {
			continue
		}

		filtered = append(filtered, datasourceInfoForVariant(info, variant))
	}

	return filtered
}

func (a *Authorizer) featureAllowed(ctx context.Context, feature string) bool {
	caller, hasUser := a.requestCaller(ctx)
	if !hasUser && a.authRequired {
		return false
	}

	_, ok := a.matchingVariant(caller, ruleKey(feature, ""), nil)

	return ok
}

// isAllowed checks if the request context is authorized to access the datasource.
func (a *Authorizer) isAllowed(ctx context.Context, dsType, dsName string) bool {
	_, ok := a.routeName(ctx, dsType, dsName)

	return ok
}

func (a *Authorizer) routeName(ctx context.Context, dsType, dsName string) (string, bool) {
	caller, hasUser := a.requestCaller(ctx)
	if !hasUser && a.authRequired {
		return "", false
	}

	decision, _ := ctx.Value(authzDecisionKey{}).(*AuthzDecision)

	switch dsType {
	case "datasources", "access", "infrastructure", "embed", "workflows":
		// No datasource data: the listings are filtered in their handlers,
		// the infrastructure access list holds no credentials, and embeddings
		// are infrastructure. Open to any authenticated user. The workflows
		// handler authorizes each workflow itself.
		return "", true
	case "ethnode", "github", "uploads", "faucet":
		// Type-level rules (no per-name granularity).
		_, ok := a.matchingVariant(caller, ruleKey(dsType, ""), decision)

		return "", ok
	case "devnet":
		// Per-route feature rules, keyed on the first path segment.
		if dsName == handlers.DevnetTokenRoute && !hasUser {
			return "", false
		}

		_, ok := a.matchingVariant(caller, ruleKey(dsType, dsName), decision)

		return "", ok
	case "clickhouse", "prometheus", "benchmarkoor":
		variant, ok := a.matchingVariant(caller, ruleKey(dsType, dsName), decision)
		if !ok {
			return "", false
		}

		if variant.routeName == "" {
			return dsName, true
		}

		return variant.routeName, true
	default:
		// Unrecognised route type: deny authenticated users. Without auth
		// (mode "none") nothing is restricted.
		return "", !hasUser
	}
}

// A nil caller is auth mode "none". decision, when set, receives the
// outcome of the last evaluation.
func (a *Authorizer) matchingVariant(caller *cedarCaller, key string, decision *AuthzDecision) (datasourceVariantRule, bool) {
	variants, exists := a.rules[key]

	if caller == nil {
		// No auth user in context (none mode): no restriction; select the
		// first configured backend when there is one.
		if !exists {
			return datasourceVariantRule{}, true
		}

		if len(variants) == 0 {
			return datasourceVariantRule{}, false
		}

		return variants[0], true
	}

	// Default deny: an unknown datasource or unconfigured feature has no rule.
	for _, variant := range variants {
		if a.authorize(*caller, variant, decision) {
			return variant, true
		}
	}

	return datasourceVariantRule{}, false
}

func (a *Authorizer) authorize(caller cedarCaller, rule datasourceVariantRule, decision *AuthzDecision) bool {
	principal := caller.principal
	result, diag := cedar.Authorize(a.policies, requestEntities{static: a.entities, principal: principal}, cedar.Request{
		Principal: principal.UID,
		Action:    rule.action,
		Resource:  rule.resource,
		Context:   caller.context,
	})

	for _, evalErr := range diag.Errors {
		a.log.WithFields(logrus.Fields{
			"policy":    evalErr.PolicyID,
			"principal": principal.UID.String(),
			"resource":  rule.resource.String(),
		}).Warn("Authorization policy failed to evaluate: " + evalErr.Message)

		// Cedar skips a policy that errors, so a broken forbid would let a
		// matching permit through.
		if policy := a.policies.Get(evalErr.PolicyID); policy != nil && policy.Effect() == cedar.Forbid {
			result = cedar.Deny
			diag.Reasons = append(diag.Reasons[:0], types.DiagnosticReason{PolicyID: evalErr.PolicyID})
		}
	}

	if decision != nil {
		*decision = AuthzDecision{
			Principal: principal.UID.String(),
			Action:    rule.action.String(),
			Resource:  rule.resource.String(),
			Allowed:   result == cedar.Allow,
		}

		for _, reason := range diag.Reasons {
			decision.Policies = append(decision.Policies, string(reason.PolicyID))
		}
	}

	return result == cedar.Allow
}

// AuthorizeWorkflow reports whether the caller in ctx may perform action
// (dispatch or read) on the workflow with the given id. With audit set, the
// decision is recorded in the request's audit entry.
func (a *Authorizer) AuthorizeWorkflow(ctx context.Context, action, id string, audit bool) bool {
	caller, hasUser := a.requestCaller(ctx)
	if !hasUser {
		return !a.authRequired
	}

	resource := types.NewEntityUID(entityWorkflow, types.String(id))
	if _, ok := a.entities[resource]; !ok {
		return false
	}

	var decision *AuthzDecision
	if audit {
		decision, _ = ctx.Value(authzDecisionKey{}).(*AuthzDecision)
	}

	return a.authorize(*caller, datasourceVariantRule{
		action:   types.NewEntityUID(entityAction, types.String(action)),
		resource: resource,
	}, decision)
}

// cedarCaller is the Cedar principal and request context of the caller.
type cedarCaller struct {
	principal types.Entity
	context   types.Record
}

// requestCaller builds the Cedar principal and context for the authenticated
// user in the request context, resolving a delegation's permissions to the
// configured resources. Works across both auth modes:
//   - OIDC mode: proxy.AuthUser
//   - OAuth mode: auth.AuthUser, whose orgs are its groups and whose
//     principal is User::"github:<GitHub user id>"
//   - None mode: returns false (no restriction)
func (a *Authorizer) requestCaller(ctx context.Context) (*cedarCaller, bool) {
	if user := GetAuthUser(ctx); user != nil {
		return &cedarCaller{principal: principalEntity(user), context: requestContext(a.delegationContext(user.Delegation), isNodeRead(ctx))}, true
	}

	if user := auth.GetAuthUser(ctx); user != nil {
		principal := principalEntity(&AuthUser{
			Subject:       user.Subject,
			Username:      user.Username,
			Groups:        user.Orgs,
			PrincipalType: PrincipalTypeUser,
			PrincipalID:   "github:" + strconv.FormatInt(user.GitHubID, 10),
		})

		return &cedarCaller{principal: principal, context: requestContext(nil, isNodeRead(ctx))}, true
	}

	return nil, false
}

func (a *Authorizer) delegationContext(delegation *Delegation) *delegationContext {
	if delegation == nil {
		return nil
	}

	perm := delegation.Permissions
	resolved := &delegationContext{delegated: true, allData: perm.AllData}

	for _, id := range perm.Datasources {
		kind, name, ok := strings.Cut(id, "/")
		if !ok || !slices.Contains(datasourceTypes, kind) {
			continue
		}

		rules := a.rules[ruleKey(kind, name)]
		if len(rules) == 0 {
			continue
		}

		resolved.datasources = append(resolved.datasources, types.NewEntityUID(entityDatasource, types.String(id)))
		for _, rule := range rules {
			resolved.datasources = append(resolved.datasources, rule.resource)
		}
	}

	for _, id := range perm.Workflows {
		uid := types.NewEntityUID(entityWorkflow, types.String(id))
		if _, ok := a.entities[uid]; ok {
			resolved.workflows = append(resolved.workflows, uid)
		}
	}

	for _, feature := range perm.Features {
		if slices.Contains(delegableFeatures, feature) {
			resolved.features = append(resolved.features, types.NewEntityUID(entityFeature, types.String(feature)))
		}
	}

	return resolved
}

var (
	datasourceTypes   = []string{"clickhouse", "prometheus", "benchmarkoor"}
	delegableFeatures = []string{FeatureEthNode, FeatureFaucet, FeatureUploads}
)

// ruleKey builds the map key for an authorization rule.
func ruleKey(dsType, dsName string) string {
	if dsName == "" {
		return dsType
	}

	return dsType + ":" + dsName
}

func clickHouseVariantRules(ds ClickHouseClusterConfig) []datasourceVariantRule {
	if len(ds.Variants) == 0 {
		return []datasourceVariantRule{{
			routeName:   ds.Name,
			allowedOrgs: append([]string(nil), ds.AllowedOrgs...),
			metadata:    metadataValue("database", ds.Database),
		}}
	}

	rules := make([]datasourceVariantRule, 0, len(ds.Variants))
	for i, variant := range ds.Variants {
		rules = append(rules, datasourceVariantRule{
			routeName:   datasourceVariantRouteName(ds.Name, i),
			allowedOrgs: append([]string(nil), variant.AllowedOrgs...),
			metadata:    metadataValue("database", variant.Database),
			isVariant:   true,
			variantName: variant.Name,
		})
	}

	return rules
}

func prometheusVariantRules(ds PrometheusInstanceConfig) []datasourceVariantRule {
	if len(ds.Variants) == 0 {
		return []datasourceVariantRule{{
			routeName:   ds.Name,
			allowedOrgs: append([]string(nil), ds.AllowedOrgs...),
			metadata:    metadataValue("url", ds.URL),
		}}
	}

	rules := make([]datasourceVariantRule, 0, len(ds.Variants))
	for i, variant := range ds.Variants {
		rules = append(rules, datasourceVariantRule{
			routeName:   datasourceVariantRouteName(ds.Name, i),
			allowedOrgs: append([]string(nil), variant.AllowedOrgs...),
			metadata:    metadataValue("url", variant.URL),
			isVariant:   true,
			variantName: variant.Name,
		})
	}

	return rules
}

func datasourceInfoForVariant(info ptypes.DatasourceInfo, variant datasourceVariantRule) ptypes.DatasourceInfo {
	if len(variant.metadata) == 0 {
		return info
	}

	info.Metadata = variant.metadata

	return info
}
