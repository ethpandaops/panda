package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/internal/version"
	"github.com/ethpandaops/panda/pkg/cartographoor"
	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/consensusspecs"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/observability"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/resource"
	"github.com/ethpandaops/panda/pkg/searchsvc"
	"github.com/ethpandaops/panda/pkg/serverapi"
	"github.com/ethpandaops/panda/runbooks"
)

type Service interface {
	Start(ctx context.Context) error
	Stop() error
}

type service struct {
	log                  logrus.FieldLogger
	cfg                  config.ServerConfig
	resourceRegistry     resource.Registry
	searchService        *searchsvc.Service
	proxyService         proxy.Service
	uploads              *uploadStore
	moduleRegistry       *module.Registry
	cartographoorClient  cartographoor.CartographoorClient
	specsRegistry        *consensusspecs.Registry
	runbookRegistry      *runbooks.Registry
	proxyAuthMetadata    *serverapi.ProxyAuthMetadataResponse
	credentials          *credentialController
	cleanup              func(context.Context) error
	httpClient           *http.Client
	mcpServer            *mcpserver.MCPServer
	sseServer            *mcpserver.SSEServer
	streamableHTTPServer *mcpserver.StreamableHTTPServer
	connectionMCP        http.Handler
	listeners            Listeners
	httpServers          []*http.Server
	mu                   sync.Mutex
	done                 chan struct{}
	running              bool

	faucetJobsOnce sync.Once
	faucetJobsInst *faucetJobs

	blockArchiveCacheOnce         sync.Once
	blockArchiveNetworksCacheInst *blockArchiveNetworksCache

	delegationAudiences map[string]string

	views callerViews

	operationIndex operationSimilarity

	registryOnce sync.Once
	registry     *operations.Registry
	registryErr  error
}

func NewService(
	log logrus.FieldLogger,
	cfg config.ServerConfig,
	resourceRegistry resource.Registry,
	searchSvc *searchsvc.Service,
	proxySvc proxy.Service,
	moduleReg *module.Registry,
	cartographoorClient cartographoor.CartographoorClient,
	specsReg *consensusspecs.Registry,
	runbookReg *runbooks.Registry,
	proxyAuthMetadata *serverapi.ProxyAuthMetadataResponse,
	credentials *credentialController,
	cleanup func(context.Context) error,
) Service {
	return &service{
		log:                 log.WithField("component", "server"),
		cfg:                 cfg,
		resourceRegistry:    resourceRegistry,
		searchService:       searchSvc,
		proxyService:        proxySvc,
		uploads:             newUploadStore(),
		moduleRegistry:      moduleReg,
		cartographoorClient: cartographoorClient,
		specsRegistry:       specsReg,
		runbookRegistry:     runbookReg,
		proxyAuthMetadata:   proxyAuthMetadata,
		credentials:         credentials,
		cleanup:             cleanup,
		httpClient: &http.Client{
			Transport:     &version.Transport{},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		done: make(chan struct{}),
	}
}

func (s *service) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()

		return errors.New("server already running")
	}

	s.running = true
	s.mu.Unlock()

	s.log.WithField("version", version.Version).Info("Starting MCP server")

	s.buildLocalMCP()

	go s.uploads.sweeper(s.done)

	return s.runHTTP(ctx)
}

func (s *service) Stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.running {
		return nil
	}

	s.log.Info("Stopping MCP server")

	if s.credentials != nil {
		s.credentials.Stop()
	}

	s.faucetJobStore().stop()
	close(s.done)
	s.running = false

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := s.shutdownHTTP(shutdownCtx); err != nil {
		s.log.WithError(err).Error("Failed to shutdown HTTP listeners")
	}

	if s.sseServer != nil {
		if err := s.sseServer.Shutdown(shutdownCtx); err != nil {
			s.log.WithError(err).Error("Failed to shutdown SSE server")
		}
	}

	if s.streamableHTTPServer != nil {
		if err := s.streamableHTTPServer.Shutdown(shutdownCtx); err != nil {
			s.log.WithError(err).Error("Failed to shutdown Streamable HTTP server")
		}
	}

	if s.cleanup != nil {
		if err := s.cleanup(shutdownCtx); err != nil {
			s.log.WithError(err).Error("Failed to stop server dependencies")
		}
	}

	s.log.Info("MCP server stopped")

	return nil
}

func (s *service) buildLocalMCP() {
	s.mcpServer = s.newAgentMCPServer(
		mcpserver.WithResourceCapabilities(true, true),
		mcpserver.WithLogging(),
	)

	s.registerResources()
}

func (s *service) registerResources() {
	for _, res := range s.resourceRegistry.ListStatic() {
		s.log.WithField("uri", res.URI).Debug("Registering static resource with MCP server")

		uri := res.URI
		s.mcpServer.AddResource(res, s.createResourceHandler(uri))
	}

	for _, tmpl := range s.resourceRegistry.ListTemplates() {
		templateURI := ""
		if tmpl.URITemplate != nil {
			templateURI = tmpl.URITemplate.Raw()
		}

		s.log.WithField("template", templateURI).Debug("Registering template resource with MCP server")

		s.mcpServer.AddResourceTemplate(tmpl, s.createResourceTemplateHandler())
	}
}

func (s *service) wrapToolHandler(toolName string, handler mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		startTime := time.Now()

		result, err := handler(ctx, req)

		duration := time.Since(startTime).Seconds()
		observability.ToolCallDuration.WithLabelValues(toolName).Observe(duration)

		if err != nil {
			observability.ToolCallsTotal.WithLabelValues(toolName, "error").Inc()

			return nil, err
		}

		observability.ToolCallsTotal.WithLabelValues(toolName, "success").Inc()

		return result, nil
	}
}

func (s *service) createResourceHandler(uri string) mcpserver.ResourceHandlerFunc {
	return func(ctx context.Context, req mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
		content, mimeType, err := s.resourceRegistry.Read(ctx, uri)
		if err != nil {
			return nil, s.resourceReadError(uri, err)
		}

		return []mcp.ResourceContents{
			mcp.TextResourceContents{
				URI:      uri,
				MIMEType: mimeType,
				Text:     content,
			},
		}, nil
	}
}

func (s *service) createResourceTemplateHandler() mcpserver.ResourceTemplateHandlerFunc {
	return func(ctx context.Context, req mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
		content, mimeType, err := s.resourceRegistry.Read(ctx, req.Params.URI)
		if err != nil {
			return nil, s.resourceReadError(req.Params.URI, err)
		}

		return []mcp.ResourceContents{
			mcp.TextResourceContents{
				URI:      req.Params.URI,
				MIMEType: mimeType,
				Text:     content,
			},
		}, nil
	}
}

func (s *service) resourceReadError(uri string, readErr error) error {
	candidates := s.resolveResources(uri, 5)
	if len(candidates) == 0 {
		return readErr
	}

	suggestions := make([]string, 0, len(candidates))
	for _, c := range candidates {
		suggestions = append(suggestions, c.URI)
	}

	return fmt.Errorf("%w; did you mean: %s", readErr, strings.Join(suggestions, ", "))
}

var _ Service = (*service)(nil)
