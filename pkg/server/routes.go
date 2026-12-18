package server

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/grant"
)

type credential string

const (
	credAnyone     credential = "anyone"
	credOperator   credential = "operator"
	credConnection credential = "connection"
	credSession    credential = "session"
	credUploadLink credential = "upload link"
)

const anyMethod = "*"

type route struct {
	method     string
	pattern    string
	credential credential
	handler    http.Handler
}

func (s *service) routes() []route {
	sse := s.sseServer
	operatorMCP := serveSkills(agentSkills, s.streamableHTTPServer)

	routes := []route{
		{http.MethodGet, "/health", credAnyone, http.HandlerFunc(handleHealth)},
		{http.MethodGet, "/ready", credAnyone, http.HandlerFunc(s.handleReady)},
		{http.MethodGet, "/skills/*", credAnyone, http.HandlerFunc(handleSkillFile)},

		{http.MethodGet, "/api/v1/proxy/auth", credOperator, http.HandlerFunc(s.handleAPIProxyAuthMetadata)},
		{http.MethodGet, "/api/v1/infrastructure", credOperator, http.HandlerFunc(s.handleAPIInfrastructure)},
		{http.MethodGet, "/api/v1/auth/status", credOperator, http.HandlerFunc(s.handleAuthStatus)},
		{http.MethodPost, "/api/v1/auth/login", credOperator, http.HandlerFunc(s.handleAuthLogin)},
		{http.MethodGet, "/api/v1/auth/login", credOperator, http.HandlerFunc(s.handleAuthLoginState)},
		{http.MethodPost, "/api/v1/auth/logout", credOperator, http.HandlerFunc(s.handleAuthLogout)},
		{http.MethodGet, "/api/v1/search/examples", credOperator, http.HandlerFunc(s.handleAPISearchExamples)},
		{http.MethodGet, "/api/v1/search/runbooks", credOperator, http.HandlerFunc(s.handleAPISearchRunbooks)},
		{http.MethodGet, "/api/v1/search/eips", credOperator, http.HandlerFunc(s.handleAPISearchEIPs)},
		{http.MethodGet, "/api/v1/search/consensus-specs", credOperator, http.HandlerFunc(s.handleAPISearchSpecs)},
		{http.MethodGet, "/api/v1/search/operations", credOperator, http.HandlerFunc(s.handleAPISearchOperations)},
		{http.MethodPost, "/api/v1/build/trigger", credOperator, http.HandlerFunc(s.handleAPIBuildTrigger)},
		{http.MethodPost, "/api/v1/build/status", credOperator, http.HandlerFunc(s.handleAPIBuildStatus)},
		{anyMethod, "/api/v2/operations/{operationID}", credOperator, http.HandlerFunc(s.handleAPIOperation)},
		{http.MethodGet, "/api/v2/catalog", credOperator, http.HandlerFunc(s.handleCommandCatalog)},
		{anyMethod, "/api/v1/operations/{operationID}", credOperator, http.HandlerFunc(handleRetiredRoute)},
		{anyMethod, "/api/v1/datasources", credOperator, http.HandlerFunc(handleRetiredRoute)},
		{anyMethod, "/api/v1/resources", credOperator, http.HandlerFunc(handleRetiredRoute)},
		{anyMethod, "/api/v1/resources/read", credOperator, http.HandlerFunc(handleRetiredRoute)},
		{anyMethod, "/api/v1/workflows", credOperator, http.HandlerFunc(handleRetiredRoute)},
		{anyMethod, "/api/v1/workflows/dispatch", credOperator, http.HandlerFunc(handleRetiredRoute)},
		{anyMethod, "/api/v1/workflows/run-status", credOperator, http.HandlerFunc(handleRetiredRoute)},
		{anyMethod, "/api/v1/uploads", credOperator, http.HandlerFunc(handleRetiredRoute)},
		{anyMethod, "/sse", credOperator, sse},
		{anyMethod, "/sse/*", credOperator, sse},
		{anyMethod, "/message", credOperator, sse},
		{anyMethod, "/message/*", credOperator, sse},
		{anyMethod, "/mcp", credOperator, operatorMCP},
		{anyMethod, "/mcp/*", credOperator, operatorMCP},

		{anyMethod, "/mcp", credConnection, s.connectionMCP},
		{http.MethodGet, "/api/v2/search", credConnection, http.HandlerFunc(s.handleConnectionSearch)},
		{http.MethodGet, "/api/v2/catalog", credConnection, http.HandlerFunc(s.handleCommandCatalog)},
		{http.MethodPost, "/api/v2/operations/{operationID}", credConnection, http.HandlerFunc(s.handleConnectionOperation)},
		{http.MethodGet, "/api/v1/search", credConnection, http.HandlerFunc(s.handleConnectionSearch)},
		{http.MethodPost, "/api/v1/operations/{operationID}", credConnection, http.HandlerFunc(s.handleConnectionOperation)},
	}

	if !s.cfg.UploadsEnabled() {
		return append(routes,
			route{anyMethod, "/api/v1/uploads/*", credOperator, http.HandlerFunc(s.handleUploadsDisabled)},
		)
	}

	return append(routes,
		route{http.MethodPost, "/api/v1/uploads/publish", credOperator, http.HandlerFunc(s.handleUploadPublish)},
		route{http.MethodDelete, "/api/v1/uploads/published", credOperator, http.HandlerFunc(s.handleUploadDeletePublished)},
		route{http.MethodGet, "/u/{id}", credOperator, http.HandlerFunc(s.handleUploadPreviewPage)},
		route{http.MethodGet, "/u/{id}/raw", credOperator, http.HandlerFunc(s.handleUploadServeRaw)},
		route{http.MethodGet, "/u/{id}", credSession, http.HandlerFunc(s.handleUploadPreviewPage)},
		route{http.MethodGet, "/u/{id}/raw", credSession, http.HandlerFunc(s.handleUploadServeRaw)},
		route{http.MethodPost, "/api/v1/uploads/publish", credSession, http.HandlerFunc(s.handleUploadPublish)},
		route{http.MethodPut, "/upload/{token}", credUploadLink, http.HandlerFunc(s.handleUploadLink)},
	)
}

func (s *service) logRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if strings.HasPrefix(path, "/upload/") {
			path = "/upload/{token}"
		}

		if path != "/health" && path != "/ready" {
			s.log.WithFields(logrus.Fields{"method": r.Method, "path": path, "user_agent": r.UserAgent()}).Info("Request")
		}

		next.ServeHTTP(w, r)
	})
}

func handleRetiredRoute(w http.ResponseWriter, _ *http.Request) {
	writeAPIError(w, http.StatusUpgradeRequired,
		"this client is older than the panda server, whose operations now answer at /api/v2/operations/{id} with typed results; run panda upgrade")
}

type listenerAuth map[credential]func(http.Handler) http.Handler

func passThrough(next http.Handler) http.Handler { return next }

func mountRoutes(r chi.Router, routes []route, auth listenerAuth) {
	for _, rt := range routes {
		authenticate, ok := auth[rt.credential]
		if !ok {
			continue
		}

		if rt.method == anyMethod {
			r.With(authenticate).Handle(rt.pattern, rt.handler)
		} else {
			r.With(authenticate).Method(rt.method, rt.pattern, rt.handler)
		}
	}
}

func (s *service) buildMCPTransports(trusted *TrustedListener) {
	sseOpts := []mcpserver.SSEOption{mcpserver.WithKeepAlive(true)}
	if trusted != nil && trusted.BaseURL != "" {
		sseOpts = append(sseOpts, mcpserver.WithBaseURL(trusted.BaseURL))
	}

	s.sseServer = mcpserver.NewSSEServer(s.mcpServer, sseOpts...)
	s.streamableHTTPServer = mcpserver.NewStreamableHTTPServer(s.mcpServer)
	s.connectionMCP = s.buildConnectionMCP()
}

func (s *service) trustedHandler(guards ...func(http.Handler) http.Handler) http.Handler {
	r := chi.NewRouter()
	r.Use(s.logRequest, attributionMiddleware)

	mountRoutes(r, s.routes(), s.trustedCredentials())

	var handler http.Handler = r
	for _, guard := range guards {
		handler = guard(handler)
	}

	return handler
}

func (s *service) trustedCredentials() listenerAuth {
	return listenerAuth{
		credAnyone:     passThrough,
		credOperator:   s.asOperator,
		credUploadLink: s.asOperator,
	}
}

func (s *service) publicHandler(identity Identity) http.Handler {
	r := chi.NewRouter()
	r.Use(s.logRequest)

	mountRoutes(r, s.routes(), s.publicCredentials(identity))
	identity.Routes(r)

	return r
}

func (s *service) publicCredentials(identity Identity) listenerAuth {
	limit := limitRequestBody(publicRequestBodyLimit)

	return listenerAuth{
		credAnyone:     passThrough,
		credConnection: chi.Chain(limit, identity.AgentMiddleware, s.asConnection).Handler,
		credSession:    chi.Chain(limit, identity.PersonMiddleware, asPerson).Handler,
		credUploadLink: passThrough,
	}
}

func (s *service) asOperator(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(withAuthority(r.Context(), s.operatorAuthority())))
	})
}

func (s *service) asConnection(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if conn, ok := grant.ConnectionFrom(r.Context()); ok {
			r = r.WithContext(withAuthority(r.Context(), s.connectionAuthority(conn)))
		}

		next.ServeHTTP(w, r)
	})
}

func asPerson(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if principal, ok := grant.PersonFrom(r.Context()); ok {
			r = r.WithContext(withAuthority(r.Context(), personAuthority(principal)))
		}

		next.ServeHTTP(w, r)
	})
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (s *service) handleReady(w http.ResponseWriter, _ *http.Request) {
	if s.proxyService == nil || !s.proxyService.Ready() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("not ready"))

		return
	}

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ready"))
}
