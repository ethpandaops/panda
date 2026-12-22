package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

const (
	hostedRequestBodyLimit   = 1 << 20
	hostedProxyResponseLimit = 4 << 20
)

func requestOwner(ctx context.Context) string {
	auth, _ := authorityFrom(ctx)

	return auth.owner()
}

func requestGrant(ctx context.Context) string {
	auth, ok := authorityFrom(ctx)
	if !ok || auth.kind != principalConnection {
		return ""
	}

	return auth.grantID
}

func (s *service) buildHostedMCP() http.Handler {
	return serveSkills(agentSkills, mcpserver.NewStreamableHTTPServer(s.newAgentMCPServer(),
		mcpserver.WithStateLess(true),
		mcpserver.WithHTTPContextFunc(func(ctx context.Context, r *http.Request) context.Context {
			return carryAuthority(ctx, r.Context())
		}),
	))
}

func (s *service) handleHostedSearch(w http.ResponseWriter, r *http.Request) {
	caller, ok := connectionFrom(r.Context())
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
	caller, ok := connectionFrom(r.Context())

	var req struct {
		Args map[string]any `json:"args"`
	}

	if r.ContentLength != 0 {
		if err := decodeJSONNumbers(r.Body, &req); err != nil {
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

	status, body, err := s.callOperation(r.Context(), caller, id, req.Args, found && op.trigger())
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
