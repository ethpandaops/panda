package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/ethpandaops/panda/pkg/hosted"
)

const (
	hostedRequestBodyLimit   = 1 << 20
	hostedProxyResponseLimit = 4 << 20
)

func requestOwner(ctx context.Context) string {
	if conn, ok := hosted.CallerFrom(ctx); ok && conn != nil {
		return conn.Principal
	}

	principal, _ := hosted.PersonFrom(ctx)

	return principal
}

func (s *service) buildHostedMCP() http.Handler {
	return serveSkills(agentSkills, mcpserver.NewStreamableHTTPServer(s.newAgentMCPServer(hostedAgentCaller),
		mcpserver.WithStateLess(true),
		mcpserver.WithHTTPContextFunc(func(ctx context.Context, r *http.Request) context.Context {
			return hosted.CarryCaller(ctx, r.Context())
		}),
	))
}

func (s *service) handleHostedSearch(w http.ResponseWriter, r *http.Request) {
	caller, ok := hostedAgentCaller(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "not authenticated")

		return
	}

	result, err := s.agentSearch(caller, agentSearchRequest{Query: r.URL.Query().Get("q")})
	caller.recordUse(r.Context(), "search", err != nil, false)

	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())

		return
	}

	writeJSON(w, http.StatusOK, result)
}

func (s *service) handleHostedOperation(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "operationID")
	caller, ok := hostedAgentCaller(r.Context())

	var req struct {
		Args map[string]any `json:"args"`
	}

	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			if ok {
				caller.recordUse(r.Context(), recordedOperation(id), true, false)
			}

			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeAPIError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body is larger than %d bytes", hostedRequestBodyLimit))
				return
			}

			writeAPIError(w, http.StatusBadRequest, "body must be JSON {\"args\": {...}}")
			return
		}
	}

	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "not authenticated")

		return
	}

	op, found := catalogOperationByID(id)

	status, body, err := s.callOperation(r.Context(), caller, id, req.Args, found && op.Trigger)
	if err != nil {
		if status == http.StatusForbidden {
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope"`)
		}

		writeAPIError(w, status, err.Error())

		return
	}

	contentType := "application/json"
	if !json.Valid([]byte(body)) {
		contentType = "text/plain; charset=utf-8"
	}

	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func (s *service) buildHostedHandler() http.Handler {
	r := chi.NewRouter()

	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	r.Get("/ready", func(w http.ResponseWriter, _ *http.Request) {
		if s.proxyService == nil || !s.proxyService.Ready() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("not ready"))

			return
		}

		_, _ = w.Write([]byte("ready"))
	})

	r.Get("/skills/*", handleSkillFile)

	s.mountHostedAgentRoutes(r, s.hosted.AgentMiddleware)

	if s.cfg.UploadsEnabled() {
		r.Group(func(r chi.Router) {
			r.Use(limitRequestBody(hostedRequestBodyLimit), s.hosted.PersonMiddleware)
			r.Get("/u/{id}", s.handleUploadPreviewPage)
			r.Get("/u/{id}/raw", s.handleUploadServeRaw)
			r.Post("/api/v1/uploads/publish", s.handleUploadPublish)
		})
		r.Put("/upload/{token}", s.handleUploadLink)
	}

	s.hosted.Routes(r)

	return r
}

func (s *service) mountHostedAgentRoutes(r chi.Router, authenticate func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(limitRequestBody(hostedRequestBodyLimit), authenticate)
		r.Handle("/mcp", s.buildHostedMCP())
		r.Get("/api/v1/search", s.handleHostedSearch)
		r.Post("/api/v1/operations/{operationID}", s.handleHostedOperation)
	})
}

func limitRequestBody(limit int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > limit {
				writeAPIError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body is larger than %d bytes", limit))
				return
			}

			r.Body = http.MaxBytesReader(w, r.Body, limit)
			next.ServeHTTP(w, r)
		})
	}
}
