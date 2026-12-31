package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/auth"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
	"github.com/ethpandaops/panda/pkg/types"
)

const (
	githubTriggerBurst           = 10
	githubTriggerRefillPerMinute = 1

	uploadsBurst           = 20
	uploadsRefillPerMinute = 60
)

type Server interface {
	Start(ctx context.Context) error

	Stop(ctx context.Context) error

	URL() string

	ClickHouseDatasources() []string

	PrometheusDatasources() []string
}

type server struct {
	log     logrus.FieldLogger
	cfg     ServerConfig
	httpSrv *http.Server
	mux     *chi.Mux
	url     string

	authenticator        Authenticator
	authService          auth.AuthorizationServer
	authorizer           *Authorizer
	rateLimiter          *RateLimiter
	githubTriggerLimiter *RateLimiter
	auditor              *Auditor

	clickhouseHandler   *handlers.ClickHouseHandler
	prometheusHandler   *handlers.PrometheusHandler
	ethNodeHandler      *handlers.EthNodeHandler
	faucetHandler       *handlers.FaucetHandler
	benchmarkoorHandler *handlers.BenchmarkoorHandler
	devnetHandler       *handlers.DevnetHandler
	uploadsHandler      *handlers.UploadsHandler
	uploadsLimiter      *RateLimiter
	embeddingService    *EmbeddingService
	embeddingServiceV2  *EmbeddingService
	githubHandler       *handlers.GitHubHandler
	workflowsHandler    *handlers.WorkflowsHandler

	autodiscoverHTTPClient   *http.Client
	autodiscoverPortResolver publishedPortResolver
	autodiscoverTargets      map[string]string
	autodiscoverCancel       context.CancelFunc
	autodiscoverWG           sync.WaitGroup
	autodiscoverMu           sync.Mutex
	staticClickHouseNames    map[string]struct{}
	dynamicClickHouseNames   map[string]struct{}
	staticAutodiscoverWarns  map[string]struct{}

	mu        sync.RWMutex
	started   bool
	serveDone chan struct{}
}

var (
	_ Server  = (*server)(nil)
	_ Service = (*server)(nil)
)

func NewServer(log logrus.FieldLogger, cfg ServerConfig) (Server, error) {
	hostURL, port := advertisedURLs(cfg.Server.ListenAddr)

	s, err := newServer(log, cfg, hostURL, port)
	if err != nil {
		return nil, err
	}

	s.autodiscoverPortResolver = newDockerPublishedPortResolver()

	return s, nil
}

func newServer(log logrus.FieldLogger, cfg ServerConfig, hostURL, port string) (*server, error) {
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validating proxy config: %w", err)
	}

	s := &server{
		log: log.WithField("component", "proxy"),
		cfg: cfg,
		mux: chi.NewRouter(),
		url: hostURL,
		autodiscoverHTTPClient: &http.Client{
			Timeout: 5 * time.Second,
		},
	}

	switch cfg.Auth.Mode {
	case AuthModeNone:
		s.authenticator = NewNoneAuthenticator(log)
	case AuthModeOAuth:
		authCfg := auth.Config{
			Enabled:         true,
			IssuerURL:       cfg.Auth.IssuerURL,
			GitHub:          cfg.Auth.GitHub,
			AllowedOrgs:     append([]string(nil), cfg.Auth.AllowedOrgs...),
			Tokens:          cfg.Auth.Tokens,
			AccessTokenTTL:  cfg.Auth.AccessTokenTTL,
			RefreshTokenTTL: cfg.Auth.RefreshTokenTTL,
			SuccessPage:     cfg.Auth.SuccessPage,
		}

		authSvc, err := auth.NewAuthorizationServer(log, authCfg)
		if err != nil {
			return nil, fmt.Errorf("creating proxy auth service: %w", err)
		}

		s.authService = authSvc
		s.authenticator = NewAuthServerAuthenticator(authSvc)
	case AuthModeOIDC:
		oidcAuth, err := NewOIDCAuthenticator(log, OIDCAuthenticatorConfig{
			Issuers: cfg.Auth.Issuers,
		})
		if err != nil {
			return nil, fmt.Errorf("creating OIDC authenticator: %w", err)
		}

		s.authenticator = oidcAuth
	default:
		return nil, fmt.Errorf("unsupported auth mode: %s", cfg.Auth.Mode)
	}

	if cfg.RateLimiting.Enabled {
		s.rateLimiter = NewRateLimiter(log, RateLimiterConfig{
			RequestsPerMinute: cfg.RateLimiting.RequestsPerMinute,
			BurstSize:         cfg.RateLimiting.BurstSize,
		})
	}

	if cfg.Audit.Enabled {
		s.auditor = NewAuditor(log, cfg.Audit)
	}

	authorizer, err := NewAuthorizer(log, cfg)
	if err != nil {
		return nil, err
	}

	s.authorizer = authorizer

	chConfigs, promConfigs, ethNodeConfig := cfg.ToHandlerConfigs()
	s.staticClickHouseNames = clickHouseConfigNameSet(chConfigs)
	s.dynamicClickHouseNames = make(map[string]struct{})
	s.staticAutodiscoverWarns = make(map[string]struct{})

	if len(chConfigs) > 0 || hasClickHouseAutodiscover(cfg.ClickHouse) {
		s.clickhouseHandler = handlers.NewClickHouseHandler(log, chConfigs)
	}

	if len(promConfigs) > 0 {
		s.prometheusHandler = handlers.NewPrometheusHandler(log, promConfigs)
	}

	if ethNodeConfig != nil {
		s.ethNodeHandler = handlers.NewEthNodeHandler(log, *ethNodeConfig)
	}

	if faucetConfig := cfg.ToFaucetHandlerConfig(); faucetConfig != nil {
		s.faucetHandler = handlers.NewFaucetHandler(log, *faucetConfig)
	}

	if benchConfigs := cfg.ToBenchmarkoorHandlerConfigs(); len(benchConfigs) > 0 {
		s.benchmarkoorHandler = handlers.NewBenchmarkoorHandler(log, benchConfigs)
	}

	if devnetConfig := cfg.ToDevnetHandlerConfig(); devnetConfig != nil {
		s.devnetHandler = handlers.NewDevnetHandler(log, *devnetConfig)
	}

	if uploadsCfg := cfg.ToUploadsHandlerConfig(); uploadsCfg != nil {
		uploadsHandler, err := handlers.NewUploadsHandler(log, *uploadsCfg)
		if err != nil {
			return nil, fmt.Errorf("creating uploads handler: %w", err)
		}

		s.uploadsHandler = uploadsHandler
		s.uploadsLimiter = NewRateLimiter(log, RateLimiterConfig{
			RequestsPerMinute: uploadsRefillPerMinute,
			BurstSize:         uploadsBurst,
		})
	}

	if cfg.Loki != nil {
		log.Warn("loki is no longer supported; ignoring the loki config block")
	}

	if cfg.Embedding != nil {
		if cfg.Embedding.Dimensions != 0 {
			log.WithFields(logrus.Fields{
				"dimensions": cfg.Embedding.Dimensions,
				"model":      cfg.Embedding.Model,
			}).Warn("embedding.dimensions is ignored by v1 embedding; use embedding_v2")
		}

		embCache, err := buildEmbeddingCache(cfg.Embedding.Cache)
		if err != nil {
			return nil, fmt.Errorf("creating embedding cache: %w", err)
		}

		s.embeddingService = NewEmbeddingService(
			log,
			embCache,
			cfg.Embedding.APIKey,
			cfg.Embedding.Model,
			cfg.Embedding.APIURL,
			0,
		)
	}

	if cfg.EmbeddingV2 != nil {
		embCacheV2, err := buildEmbeddingCache(cfg.EmbeddingV2.Cache)
		if err != nil {
			return nil, fmt.Errorf("creating v2 embedding cache: %w", err)
		}

		s.embeddingServiceV2 = NewEmbeddingServiceWithDimensions(
			log,
			embCacheV2,
			cfg.EmbeddingV2.APIKey,
			cfg.EmbeddingV2.Model,
			cfg.EmbeddingV2.APIURL,
			0,
			cfg.EmbeddingV2.Dimensions,
		)
	}

	if cfg.GitHub != nil && (cfg.GitHub.Token != "" || cfg.GitHub.App.IsSet()) {
		githubCfg := handlers.GitHubConfig{Token: cfg.GitHub.Token}

		if cfg.GitHub.App.IsSet() {
			appCfg, err := cfg.GitHub.App.ToHandlerConfig()
			if err != nil {
				return nil, fmt.Errorf("configuring GitHub App: %w", err)
			}

			githubCfg.App = appCfg
		}

		s.githubTriggerLimiter = NewRateLimiter(log, RateLimiterConfig{
			RequestsPerMinute: githubTriggerRefillPerMinute,
			BurstSize:         githubTriggerBurst,
		})

		s.githubHandler = handlers.NewGitHubHandler(log, githubCfg, s.githubTriggerLimiter)

		workflows, err := cfg.GitHub.ToWorkflows()
		if err != nil {
			return nil, err
		}

		if len(workflows) > 0 {
			s.workflowsHandler = handlers.NewWorkflowsHandler(log, githubCfg, workflows, s.githubTriggerLimiter, s.authorizer.AuthorizeWorkflow)
			s.authorizer.githubDenied = http.HandlerFunc(s.workflowsHandler.ServeGitHubActions)
		}
	}

	if s.url == "" {
		s.url = fmt.Sprintf("http://localhost:%s", port)
	}

	s.registerRoutes()

	return s, nil
}

func (s *server) registerRoutes() {
	s.mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	s.mux.HandleFunc("/ready", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.RLock()
		ready := s.started
		s.mu.RUnlock()

		if ready {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ready"))
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("not ready"))
		}
	})

	s.mux.HandleFunc("/auth/branding", s.handleBranding)

	s.mux.HandleFunc("/auth/metadata", s.handleAuthMetadata)

	chain := s.buildMiddlewareChain()

	if s.authService != nil {
		s.authService.MountRoutes(s.mux)
	}

	s.mux.Handle("/datasources", s.metricsMiddleware(chain(http.HandlerFunc(s.handleDatasources))))
	s.mux.Method(http.MethodGet, "/access", s.metricsMiddleware(chain(http.HandlerFunc(s.handleAccess))))
	s.mux.Method(http.MethodGet, "/infrastructure", s.metricsMiddleware(chain(http.HandlerFunc(s.handleInfrastructure))))

	if s.embeddingService != nil {
		s.mux.Method(http.MethodPost, "/embed", s.metricsMiddleware(chain(http.HandlerFunc(s.handleEmbed))))
		s.mux.Method(http.MethodPost, "/embed/check", s.metricsMiddleware(chain(http.HandlerFunc(s.handleEmbedCheck))))
	}

	if s.embeddingServiceV2 != nil {
		s.mux.Method(http.MethodPost, "/v2/embedding", s.metricsMiddleware(chain(http.HandlerFunc(s.handleEmbedV2))))
		s.mux.Method(http.MethodPost, "/v2/embedding/check", s.metricsMiddleware(chain(http.HandlerFunc(s.handleEmbedCheckV2))))
		s.mux.Method(http.MethodPost, "/v3/embedding", s.metricsMiddleware(chain(http.HandlerFunc(s.handleEmbedV3))))
		s.mux.Method(http.MethodPost, "/v3/embedding/check", s.metricsMiddleware(chain(http.HandlerFunc(s.handleEmbedCheckV3))))
	}

	if s.clickhouseHandler != nil {
		clickhouse := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			if caller, ok := s.authorizer.requestCaller(ctx); ok {
				ctx = handlers.WithClickHouseCaller(ctx, caller.principal.UID.String())
			}

			s.clickhouseHandler.ServeHTTP(w, r.WithContext(ctx))
		})
		s.handleSubtreeRoute("/clickhouse", s.metricsMiddleware(chain(clickhouse)))
	}

	if s.prometheusHandler != nil {
		s.handleSubtreeRoute("/prometheus", s.metricsMiddleware(chain(s.prometheusHandler)))
	}

	if s.ethNodeHandler != nil {
		s.handleSubtreeRoute("/beacon", s.metricsMiddleware(chain(s.ethNodeHandler)))
		s.handleSubtreeRoute("/execution", s.metricsMiddleware(chain(s.ethNodeHandler)))
	}

	if s.faucetHandler != nil {
		faucetLimiter := newFaucetSessionRateLimiter(faucetSessionLimit, faucetSessionWindow)
		s.handleSubtreeRoute("/faucet", s.metricsMiddleware(chain(faucetLimiter.middleware(s.faucetHandler))))
	}

	if s.benchmarkoorHandler != nil {
		s.handleSubtreeRoute("/benchmarkoor", s.metricsMiddleware(chain(s.benchmarkoorHandler)))
	}

	if s.devnetHandler != nil {
		s.handleSubtreeRoute("/devnet", s.metricsMiddleware(chain(s.devnetHandler)))
	}

	if s.workflowsHandler != nil {
		s.handleSubtreeRoute("/workflows", s.metricsMiddleware(chain(s.workflowsHandler)))
	}

	if s.githubHandler != nil {
		s.handleSubtreeRoute("/github", s.metricsMiddleware(chain(s.githubHandler)))
	}

	if s.uploadsHandler != nil {
		var uploads http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.uploadsHandler.ServeHTTP(w, r.WithContext(handlers.WithUploader(r.Context(), GetUserID(r.Context()))))
		})
		if s.uploadsLimiter != nil {
			uploads = s.uploadsLimiter.Middleware()(uploads)
		}

		s.handleSubtreeRoute("/uploads", s.metricsMiddleware(chain(uploads)))
	}
}

func (s *server) handleSubtreeRoute(pattern string, handler http.Handler) {
	base := strings.TrimSuffix(pattern, "/")

	s.mux.Handle(base, handler)
	s.mux.Handle(base+"/", handler)
	s.mux.Handle(base+"/*", handler)
}

func (s *server) buildMiddlewareChain() func(http.Handler) http.Handler {
	return func(handler http.Handler) http.Handler {
		h := handler

		if s.rateLimiter != nil {
			h = s.rateLimiter.Middleware()(h)
		}

		if s.authorizer != nil {
			h = s.authorizer.Middleware()(h)
		}

		if s.auditor != nil {
			h = s.auditor.Middleware()(h)
		}

		h = stripCallerCredentials(h)

		h = s.authenticator.Middleware()(h)

		return h
	}
}

// DatasourcesResponse is the response from the /datasources endpoint.
// This is used by the MCP server client to discover available datasources.
//
// Datasource identity is carried solely by the *Info fields. The wire format
// additionally emits and accepts a parallel name-only list per type
// (clickhouse/prometheus) for compatibility with older peers; that list
// is derived from the *Info fields and never stored separately.
type DatasourcesResponse struct {
	ClickHouseInfo     []types.DatasourceInfo `json:"clickhouse_info,omitempty"`
	PrometheusInfo     []types.DatasourceInfo `json:"prometheus_info,omitempty"`
	BenchmarkoorInfo   []types.DatasourceInfo `json:"benchmarkoor_info,omitempty"`
	DevnetInfo         []types.DatasourceInfo `json:"devnet_info,omitempty"`
	EthNodeAvailable   bool                   `json:"ethnode_available,omitempty"`
	EmbeddingAvailable bool                   `json:"embedding_available,omitempty"`
	EmbeddingModel     string                 `json:"embedding_model,omitempty"`
}

type datasourcesResponseWire struct {
	ClickHouse         []string               `json:"clickhouse,omitempty"`
	Prometheus         []string               `json:"prometheus,omitempty"`
	ClickHouseInfo     []types.DatasourceInfo `json:"clickhouse_info,omitempty"`
	PrometheusInfo     []types.DatasourceInfo `json:"prometheus_info,omitempty"`
	BenchmarkoorInfo   []types.DatasourceInfo `json:"benchmarkoor_info,omitempty"`
	DevnetInfo         []types.DatasourceInfo `json:"devnet_info,omitempty"`
	EthNodeAvailable   bool                   `json:"ethnode_available,omitempty"`
	EmbeddingAvailable bool                   `json:"embedding_available,omitempty"`
	EmbeddingModel     string                 `json:"embedding_model,omitempty"`
}

func (d DatasourcesResponse) MarshalJSON() ([]byte, error) {
	return json.Marshal(datasourcesResponseWire{
		ClickHouse:         datasourceNames(d.ClickHouseInfo),
		Prometheus:         datasourceNames(d.PrometheusInfo),
		ClickHouseInfo:     d.ClickHouseInfo,
		PrometheusInfo:     d.PrometheusInfo,
		BenchmarkoorInfo:   d.BenchmarkoorInfo,
		DevnetInfo:         d.DevnetInfo,
		EthNodeAvailable:   d.EthNodeAvailable,
		EmbeddingAvailable: d.EmbeddingAvailable,
		EmbeddingModel:     d.EmbeddingModel,
	})
}

func (d *DatasourcesResponse) UnmarshalJSON(data []byte) error {
	var wire datasourcesResponseWire
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}

	d.ClickHouseInfo = infoFromWire("clickhouse", wire.ClickHouseInfo, wire.ClickHouse)
	d.PrometheusInfo = infoFromWire("prometheus", wire.PrometheusInfo, wire.Prometheus)
	d.BenchmarkoorInfo = normalizeInfo("benchmarkoor", wire.BenchmarkoorInfo, "")
	d.DevnetInfo = normalizeInfo("devnet", wire.DevnetInfo, "")
	d.EthNodeAvailable = wire.EthNodeAvailable
	d.EmbeddingAvailable = wire.EmbeddingAvailable
	d.EmbeddingModel = wire.EmbeddingModel

	return nil
}

func datasourceNames(infos []types.DatasourceInfo) []string {
	if len(infos) == 0 {
		return nil
	}

	names := make([]string, 0, len(infos))
	for _, info := range infos {
		if info.Name != "" {
			names = append(names, info.Name)
		}
	}

	return names
}

func infoFromWire(kind string, infos []types.DatasourceInfo, names []string) []types.DatasourceInfo {
	if len(infos) > 0 {
		return normalizeInfo(kind, infos, "")
	}

	return namesToInfo(kind, names, "")
}

func (s *server) handleDatasources(w http.ResponseWriter, r *http.Request) {
	info := DatasourcesResponse{
		ClickHouseInfo:     s.ClickHouseDatasourceInfo(),
		PrometheusInfo:     s.PrometheusDatasourceInfo(),
		BenchmarkoorInfo:   s.BenchmarkoorDatasourceInfo(),
		DevnetInfo:         s.DevnetDatasourceInfo(),
		EthNodeAvailable:   s.EthNodeAvailable(),
		EmbeddingAvailable: s.EmbeddingAvailable(),
		EmbeddingModel:     s.EmbeddingModel(),
	}

	if s.authorizer != nil {
		info = s.authorizer.FilterDatasources(r.Context(), info)
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(info); err != nil {
		s.log.WithError(err).Error("Failed to encode datasources response")
	}
}

type AccessResponse struct {
	Datasources []AccessDatasource `json:"datasources"`
	Workflows   []AccessWorkflow   `json:"workflows"`
	Features    []string           `json:"features"`
}

type AccessDatasource struct {
	ID          string   `json:"id"`
	Type        string   `json:"type"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Datasets    []string `json:"datasets,omitempty"`
}

type AccessWorkflow struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
}

func (s *server) handleAccess(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if user := GetAuthUser(ctx); user != nil && user.Delegation != nil {
		person := *user
		person.Delegation = nil
		ctx = withAuthUser(ctx, &person)
	}

	info := DatasourcesResponse{
		ClickHouseInfo:   s.ClickHouseDatasourceInfo(),
		PrometheusInfo:   s.PrometheusDatasourceInfo(),
		BenchmarkoorInfo: s.BenchmarkoorDatasourceInfo(),
		EthNodeAvailable: s.EthNodeAvailable(),
	}
	info = s.authorizer.FilterDatasources(ctx, info)

	resp := AccessResponse{Datasources: []AccessDatasource{}, Workflows: []AccessWorkflow{}, Features: []string{}}

	for _, list := range [][]types.DatasourceInfo{info.ClickHouseInfo, info.PrometheusInfo, info.BenchmarkoorInfo} {
		for _, ds := range list {
			resp.Datasources = append(resp.Datasources, AccessDatasource{
				ID:          ds.Type + "/" + ds.Name,
				Type:        ds.Type,
				Name:        ds.Name,
				Description: ds.Description,
				Datasets:    datasetNames(ds.Contents),
			})
		}
	}

	if s.workflowsHandler != nil {
		for _, workflow := range s.cfg.GitHub.Workflows {
			if s.authorizer.AuthorizeWorkflow(ctx, handlers.WorkflowActionDispatch, workflow.ID, false) {
				resp.Workflows = append(resp.Workflows, AccessWorkflow{
					ID:          workflow.ID,
					Description: workflow.Description,
				})
			}
		}
	}

	if info.EthNodeAvailable {
		resp.Features = append(resp.Features, FeatureEthNode)
	}

	if s.faucetHandler != nil && s.authorizer.featureAllowed(ctx, FeatureFaucet) {
		resp.Features = append(resp.Features, FeatureFaucet)
	}

	if s.uploadsHandler != nil && s.authorizer.featureAllowed(ctx, FeatureUploads) {
		resp.Features = append(resp.Features, FeatureUploads)
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(resp); err != nil {
		s.log.WithError(err).Error("Failed to encode access response")
	}
}

type InfrastructureResponse struct {
	Access []access.Entry `json:"access"`
}

func (s *server) handleInfrastructure(w http.ResponseWriter, r *http.Request) {
	groups := callerGroups(r.Context())
	resp := InfrastructureResponse{Access: []access.Entry{}}

	if user := GetAuthUser(r.Context()); user == nil || user.Delegation == nil {
		for _, entry := range s.cfg.Access {
			if entry.Groups == nil || slices.ContainsFunc(entry.Groups, func(group string) bool { return slices.Contains(groups, group) }) {
				resp.Access = append(resp.Access, entry.Entry)
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(resp); err != nil {
		s.log.WithError(err).Error("Failed to encode infrastructure response")
	}
}

func callerGroups(ctx context.Context) []string {
	if user := GetAuthUser(ctx); user != nil {
		return user.Groups
	}

	if user := auth.GetAuthUser(ctx); user != nil {
		return user.Orgs
	}

	return nil
}

func (s *server) handleEmbed(w http.ResponseWriter, r *http.Request) {
	var req EmbedRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid request body: %v", err), http.StatusBadRequest)

		return
	}

	if len(req.Items) > maxEmbedItems {
		http.Error(w, fmt.Sprintf("too many items: %d exceeds maximum of %d", len(req.Items), maxEmbedItems), http.StatusBadRequest)

		return
	}

	resp, err := s.embeddingService.Embed(r.Context(), req.Items, "")
	if err != nil {
		s.log.WithError(err).Error("Embedding request failed")
		http.Error(w, fmt.Sprintf("embedding failed: %v", err), http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(resp); err != nil {
		s.log.WithError(err).Error("Failed to encode embedding response")
	}
}

func (s *server) handleEmbedCheck(w http.ResponseWriter, r *http.Request) {
	var req EmbedCheckRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid request body: %v", err), http.StatusBadRequest)

		return
	}

	if len(req.Hashes) > maxEmbedItems {
		http.Error(w, fmt.Sprintf("too many hashes: %d exceeds maximum of %d", len(req.Hashes), maxEmbedItems), http.StatusBadRequest)

		return
	}

	results, err := s.embeddingService.CheckCached(r.Context(), req.Hashes, "")
	if err != nil {
		s.log.WithError(err).Error("Embed check failed")
		http.Error(w, fmt.Sprintf("embed check failed: %v", err), http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(EmbedCheckResponse{
		Model:  s.embeddingService.Model(),
		Cached: results,
	}); err != nil {
		s.log.WithError(err).Error("Failed to encode embed check response")
	}
}

func (s *server) handleEmbedV2(w http.ResponseWriter, r *http.Request) {
	var req EmbedRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid request body: %v", err), http.StatusBadRequest)

		return
	}

	if len(req.Items) > maxEmbedItems {
		http.Error(w, fmt.Sprintf("too many items: %d exceeds maximum of %d", len(req.Items), maxEmbedItems), http.StatusBadRequest)

		return
	}

	resp, err := s.embeddingServiceV2.Embed(r.Context(), req.Items, "")
	if err != nil {
		s.log.WithError(err).Error("V2 embedding request failed")
		http.Error(w, fmt.Sprintf("embedding failed: %v", err), http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(resp); err != nil {
		s.log.WithError(err).Error("Failed to encode v2 embedding response")
	}
}

func (s *server) handleEmbedCheckV2(w http.ResponseWriter, r *http.Request) {
	var req EmbedCheckRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid request body: %v", err), http.StatusBadRequest)

		return
	}

	if len(req.Hashes) > maxEmbedItems {
		http.Error(w, fmt.Sprintf("too many hashes: %d exceeds maximum of %d", len(req.Hashes), maxEmbedItems), http.StatusBadRequest)

		return
	}

	results, err := s.embeddingServiceV2.CheckCached(r.Context(), req.Hashes, "")
	if err != nil {
		s.log.WithError(err).Error("V2 embed check failed")
		http.Error(w, fmt.Sprintf("embed check failed: %v", err), http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(EmbedCheckResponse{
		Model:      s.embeddingServiceV2.Model(),
		Dimensions: s.embeddingServiceV2.Dimensions(),
		Cached:     results,
	}); err != nil {
		s.log.WithError(err).Error("Failed to encode v2 embed check response")
	}
}

func (s *server) handleEmbedV3(w http.ResponseWriter, r *http.Request) {
	var req EmbedRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid request body: %v", err), http.StatusBadRequest)

		return
	}

	if len(req.Items) > maxEmbedItems {
		http.Error(w, fmt.Sprintf("too many items: %d exceeds maximum of %d", len(req.Items), maxEmbedItems), http.StatusBadRequest)

		return
	}

	if _, _, err := embedTaskParams(req.Task); err != nil || req.Task == "" {
		if err == nil {
			err = fmt.Errorf("embed task is required and must be %q or %q", EmbedTaskQuery, EmbedTaskDocument)
		}

		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	}

	resp, err := s.embeddingServiceV2.Embed(r.Context(), req.Items, req.Task)
	if err != nil {
		s.log.WithError(err).Error("V3 embedding request failed")
		http.Error(w, fmt.Sprintf("embedding failed: %v", err), http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(resp); err != nil {
		s.log.WithError(err).Error("Failed to encode v3 embedding response")
	}
}

func (s *server) handleEmbedCheckV3(w http.ResponseWriter, r *http.Request) {
	var req EmbedCheckRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid request body: %v", err), http.StatusBadRequest)

		return
	}

	if len(req.Hashes) > maxEmbedItems {
		http.Error(w, fmt.Sprintf("too many hashes: %d exceeds maximum of %d", len(req.Hashes), maxEmbedItems), http.StatusBadRequest)

		return
	}

	if _, _, err := embedTaskParams(req.Task); err != nil || req.Task == "" {
		if err == nil {
			err = fmt.Errorf("embed task is required and must be %q or %q", EmbedTaskQuery, EmbedTaskDocument)
		}

		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	}

	results, err := s.embeddingServiceV2.CheckCached(r.Context(), req.Hashes, req.Task)
	if err != nil {
		s.log.WithError(err).Error("V3 embed check failed")
		http.Error(w, fmt.Sprintf("embed check failed: %v", err), http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(EmbedCheckResponse{
		Model:      s.embeddingServiceV2.Model(),
		Dimensions: s.embeddingServiceV2.Dimensions(),
		Cached:     results,
	}); err != nil {
		s.log.WithError(err).Error("Failed to encode v3 embed check response")
	}
}

func (s *server) handleBranding(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.Auth.SuccessPage == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(s.cfg.Auth.SuccessPage); err != nil {
		s.log.WithError(err).Error("Failed to encode branding response")
	}
}

type AuthMetadataResponse struct {
	Enabled   bool   `json:"enabled"`
	Mode      string `json:"mode"`
	IssuerURL string `json:"issuer_url,omitempty"`
	ClientID  string `json:"client_id,omitempty"`
}

func (s *server) handleAuthMetadata(w http.ResponseWriter, _ *http.Request) {
	resp := AuthMetadataResponse{
		Enabled: s.cfg.Auth.Mode != AuthModeNone,
		Mode:    string(s.cfg.Auth.Mode),
	}

	if resp.Enabled {
		resp.IssuerURL = s.cfg.Auth.IssuerURL
		resp.ClientID = s.cfg.Auth.ClientID

		if s.cfg.Auth.Mode == AuthModeOIDC && len(s.cfg.Auth.Issuers) > 0 {
			resp.IssuerURL = s.cfg.Auth.Issuers[0].IssuerURL
			resp.ClientID = s.cfg.Auth.Issuers[0].ClientID
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(resp); err != nil {
		s.log.WithError(err).Error("Failed to encode auth metadata response")
	}
}

func (s *server) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.started {
		return fmt.Errorf("proxy already started")
	}

	if err := s.authenticator.Start(ctx); err != nil {
		return fmt.Errorf("starting authenticator: %w", err)
	}

	listener, err := net.Listen("tcp", s.cfg.Server.ListenAddr)
	if err != nil {
		return fmt.Errorf("binding to %s: %w", s.cfg.Server.ListenAddr, err)
	}
	if listenPortIsEphemeral(s.cfg.Server.ListenAddr) {
		s.url = urlFromListenerAddr(listener.Addr(), s.url)
	}

	s.httpSrv = &http.Server{
		Handler:           s.mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       s.cfg.Server.ReadTimeout,
		WriteTimeout:      s.cfg.Server.WriteTimeout,
		IdleTimeout:       s.cfg.Server.IdleTimeout,
		BaseContext:       func(_ net.Listener) context.Context { return ctx },
	}

	s.log.WithField("addr", s.cfg.Server.ListenAddr).Info("Starting proxy server")
	s.serveDone = make(chan struct{})

	go func() {
		defer close(s.serveDone)
		if err := s.httpSrv.Serve(listener); err != nil && err != http.ErrServerClosed {
			s.log.WithError(err).Error("Proxy server error")
		}
	}()

	s.startAutodiscoveryLocked(ctx)
	s.started = true

	return nil
}

func (s *server) Stop(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.started {
		return nil
	}

	s.stopAutodiscoveryLocked()

	if err := s.authenticator.Stop(); err != nil {
		s.log.WithError(err).Warn("Error stopping authenticator")
	}

	if s.rateLimiter != nil {
		s.rateLimiter.Stop()
	}

	if s.githubTriggerLimiter != nil {
		s.githubTriggerLimiter.Stop()
	}

	if s.uploadsLimiter != nil {
		s.uploadsLimiter.Stop()
	}

	if s.embeddingService != nil {
		if err := s.embeddingService.Close(); err != nil {
			s.log.WithError(err).Warn("Error closing embedding service")
		}
	}

	if s.embeddingServiceV2 != nil {
		if err := s.embeddingServiceV2.Close(); err != nil {
			s.log.WithError(err).Warn("Error closing v2 embedding service")
		}
	}

	if s.httpSrv != nil {
		if err := s.httpSrv.Shutdown(ctx); err != nil {
			return fmt.Errorf("shutting down proxy server: %w", err)
		}
	}
	if s.serveDone != nil {
		select {
		case <-s.serveDone:
		case <-ctx.Done():
			return fmt.Errorf("waiting for proxy server shutdown: %w", ctx.Err())
		}
	}

	s.started = false
	s.log.Info("Proxy server stopped")

	return nil
}

func (s *server) URL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.url
}

func (s *server) RegisterToken() string {
	return NoAuthToken
}

func (s *server) Ready() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.started
}

func (s *server) Invalidate() {
}

func (s *server) RevokeToken() {
}

func (s *server) ClickHouseDatasources() []string {
	if s.clickhouseHandler == nil {
		return nil
	}

	return s.clickhouseHandler.Clusters()
}

func (s *server) ClickHouseDatasourceInfo() []types.DatasourceInfo {
	if s.clickhouseHandler == nil {
		return nil
	}

	result := make([]types.DatasourceInfo, 0, len(s.clickhouseHandler.Clusters()))
	seen := make(map[string]struct{}, len(s.cfg.ClickHouse))

	for _, ch := range s.cfg.ClickHouse {
		if ch.Autodiscover {
			continue
		}

		info := types.DatasourceInfo{
			Type:        "clickhouse",
			Name:        ch.Name,
			Description: ch.Description,
			Contents:    bindingsToInfo(ch.Contains),
		}
		info.Metadata = metadataValue("database", ch.Database)
		if len(ch.Variants) > 0 {
			info.Metadata = metadataValue("database", ch.Variants[0].Database)
		}
		result = append(result, info)
		seen[ch.Name] = struct{}{}
	}

	containsByName := make(map[string][]types.DatasetBinding, len(s.cfg.ClickHouse))

	for _, ch := range s.cfg.ClickHouse {
		if len(ch.Contains) > 0 {
			containsByName[ch.Name] = bindingsToInfo(ch.Contains)
		}
	}

	for _, name := range s.clickhouseHandler.Clusters() {
		if _, ok := seen[name]; ok {
			continue
		}

		cfg, ok := s.clickhouseHandler.ClusterConfig(name)
		if !ok {
			continue
		}

		result = append(result, types.DatasourceInfo{
			Type:        "clickhouse",
			Name:        cfg.Name,
			Description: cfg.Description,
			Metadata:    metadataValue("database", cfg.Database),
			Contents:    containsByName[cfg.Name],
		})
	}

	return result
}

func (s *server) ClickHouseQuery(ctx context.Context, datasource, sql string, params url.Values) ([]byte, error) {
	if datasource == "" {
		return nil, fmt.Errorf("datasource name is required")
	}

	if s.cfg.Auth.Mode != AuthModeNone {
		return nil, fmt.Errorf(
			"in-process ClickHouseQuery requires proxy auth.mode=%q; configured auth.mode=%q cannot supply a request identity",
			AuthModeNone,
			s.cfg.Auth.Mode,
		)
	}

	requestURL := "/clickhouse/"
	if encoded := params.Encode(); encoded != "" {
		requestURL += "?" + encoded
	}

	req := httptest.NewRequest(http.MethodPost, requestURL, strings.NewReader(sql)).WithContext(ctx)
	req.Header.Set(handlers.DatasourceHeader, datasource)
	req.Header.Set("Content-Type", "text/plain")

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)

	body := rec.Body.Bytes()
	if rec.Code < 200 || rec.Code >= 300 {
		return nil, fmt.Errorf("query failed (%d): %s", rec.Code, strings.TrimSpace(string(body)))
	}

	return body, nil
}

func (s *server) PrometheusDatasources() []string {
	if len(s.cfg.Prometheus) == 0 {
		return nil
	}

	names := make([]string, 0, len(s.cfg.Prometheus))
	for _, cfg := range s.cfg.Prometheus {
		names = append(names, cfg.Name)
	}

	return names
}

func (s *server) PrometheusDatasourceInfo() []types.DatasourceInfo {
	if len(s.cfg.Prometheus) == 0 {
		return nil
	}

	result := make([]types.DatasourceInfo, 0, len(s.cfg.Prometheus))
	for _, prom := range s.cfg.Prometheus {
		info := types.DatasourceInfo{
			Type:        "prometheus",
			Name:        prom.Name,
			Description: prom.Description,
		}
		info.Metadata = metadataValue("url", prom.URL)
		if len(prom.Variants) > 0 {
			info.Metadata = metadataValue("url", prom.Variants[0].URL)
		}
		result = append(result, info)
	}

	return result
}

func (s *server) DevnetDatasourceInfo() []types.DatasourceInfo {
	devnetConfig := s.cfg.ToDevnetHandlerConfig()
	if devnetConfig == nil {
		return nil
	}

	suffix := devnetConfig.ResolvedSuffix()

	result := make([]types.DatasourceInfo, 0, len(s.cfg.DevnetServices.Services)+1)
	for _, svc := range s.cfg.DevnetServices.Services {
		result = append(result, types.DatasourceInfo{
			Type:        "devnet",
			Name:        svc.Name,
			Description: svc.Description,
			Metadata:    map[string]string{"domain_suffix": suffix},
		})
	}

	if devnetConfig.Identity != nil {
		result = append(result, types.DatasourceInfo{
			Type:        "devnet",
			Name:        handlers.DevnetTokenRoute,
			Description: "Your own short-lived devnet authenticatoor tokens: panda devnet token <network>",
			Metadata:    map[string]string{"domain_suffix": suffix},
		})
	}

	return result
}

func (s *server) BenchmarkoorDatasourceInfo() []types.DatasourceInfo {
	if len(s.cfg.Benchmarkoor) == 0 {
		return nil
	}

	result := make([]types.DatasourceInfo, 0, len(s.cfg.Benchmarkoor))

	for _, bench := range s.cfg.Benchmarkoor {
		metadata := metadataValue("url", bench.URL)
		if bench.UIURL != "" {
			if metadata == nil {
				metadata = map[string]string{}
			}

			metadata["ui_url"] = bench.UIURL
		}

		result = append(result, types.DatasourceInfo{
			Type:        "benchmarkoor",
			Name:        bench.Name,
			Description: bench.Description,
			Metadata:    metadata,
		})
	}

	return result
}

func (s *server) EthNodeAvailable() bool {
	return s.ethNodeHandler != nil
}

func (s *server) EmbeddingAvailable() bool {
	return s.embeddingService != nil || s.embeddingServiceV2 != nil
}

func (s *server) EmbeddingModel() string {
	if s.embeddingService != nil {
		return s.embeddingService.Model()
	}

	if s.embeddingServiceV2 != nil {
		return s.embeddingServiceV2.Model()
	}

	return ""
}

func advertisedURLs(listenAddr string) (string, string) {
	port := "18081"
	if _, p, err := net.SplitHostPort(listenAddr); err == nil && p != "" {
		port = p
	}

	url := fmt.Sprintf("http://localhost:%s", port)

	return url, port
}

func listenPortIsEphemeral(listenAddr string) bool {
	_, port, err := net.SplitHostPort(listenAddr)
	return err == nil && port == "0"
}

func urlFromListenerAddr(addr net.Addr, fallback string) string {
	if addr == nil {
		return fallback
	}

	host, port, err := net.SplitHostPort(addr.String())
	if err != nil || port == "" {
		return fallback
	}

	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}

	return "http://" + net.JoinHostPort(host, port)
}

func datasetNames(contents []types.DatasetBinding) []string {
	var names []string

	for _, binding := range contents {
		if !slices.Contains(names, binding.Dataset) {
			names = append(names, binding.Dataset)
		}
	}

	return names
}
