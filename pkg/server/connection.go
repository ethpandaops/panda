package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/go-chi/chi/v5"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/searchsvc"
)

const (
	publicRequestBodyLimit = 1 << 20
	delegatedResponseLimit = 4 << 20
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

func (s *service) buildConnectionMCP() http.Handler {
	return serveSkills(agentSkills, mcpserver.NewStreamableHTTPServer(s.mcpServer,
		mcpserver.WithStateLess(true),
		mcpserver.WithHTTPContextFunc(func(ctx context.Context, r *http.Request) context.Context {
			return carryAuthority(ctx, r.Context())
		}),
	))
}

func (s *service) handleConnectionSearch(w http.ResponseWriter, r *http.Request) {
	caller, ok := connectionFrom(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "not authenticated")

		return
	}

	req, err := connectionSearchRequest(r.URL.Query())

	var result agentSearchResult
	if err == nil {
		result, err = s.agentSearch(caller, req)
	}

	caller.recordUse(r.Context(), "search", err != nil, false)

	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())

		return
	}

	writeJSON(w, http.StatusOK, result)
}

func connectionSearchRequest(q url.Values) (agentSearchRequest, error) {
	req := agentSearchRequest{
		Query:    q.Get("q"),
		Type:     q.Get("type"),
		Category: q.Get("category"),
		Dataset:  q.Get("dataset"),
		Tag:      q.Get("tag"),
		Status:   q.Get("status"),
		Fork:     q.Get("fork"),
	}

	if raw := q.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > searchsvc.MaxExampleSearchLimit {
			return req, fmt.Errorf("limit must be a whole number from 1 to %d", searchsvc.MaxExampleSearchLimit)
		}

		req.Limit = limit
	}

	return req, nil
}

func (s *service) handleConnectionOperation(w http.ResponseWriter, r *http.Request) {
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
				writeAPIError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body is larger than %d bytes", publicRequestBodyLimit))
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
	media, err := s.callOperation(r.Context(), id, req.Args, found && op.trigger())

	if err == nil {
		media, err = boundedResult(media, delegatedResponseLimit)
	}

	status := resultStatus(media, err)
	caller.recordCall(r.Context(), recordedOperation(id), status)

	if err != nil {
		if status == http.StatusForbidden {
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope"`)
		}

		writeAPIError(w, status, err.Error())

		return
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	writeOperationResult(w, media, nil)
}

func boundedResult(media operations.Media, limit int64) (operations.Media, error) {
	if media.Body == nil {
		return media, nil
	}

	data, err := io.ReadAll(io.LimitReader(media.Body, limit+1))
	switch {
	case err != nil:
		return operations.Media{}, operations.NewError(http.StatusBadGateway, "reading the result: "+err.Error())
	case int64(len(data)) > limit:
		return operations.Media{}, operations.NewError(http.StatusRequestEntityTooLarge, fmt.Sprintf("result too large: more than %d bytes; narrow the request", limit))
	}

	media.Body = bytes.NewReader(data)

	return media, nil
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
