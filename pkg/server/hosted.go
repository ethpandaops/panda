package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/ethpandaops/panda/datasets"
	"github.com/ethpandaops/panda/modules/clickhouse"
	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
	"github.com/ethpandaops/panda/pkg/serverapi"
	"github.com/ethpandaops/panda/pkg/types"
)

const (
	hostedRequestBodyLimit   = 1 << 20
	hostedProxyResponseLimit = 4 << 20
)

func (s *service) callerResourceContext(ctx context.Context, w http.ResponseWriter, uri string) (context.Context, bool) {
	switch {
	case strings.HasPrefix(uri, "datasources://"):
		s.readCallerDatasources(ctx, w, strings.TrimPrefix(uri, "datasources://"))

		return ctx, true
	case strings.HasPrefix(uri, "clickhouse://"):
		name, ok := clickhouse.SchemaDatasource(uri)
		if !ok {
			writeAPIError(w, http.StatusBadRequest, "ClickHouse schema URIs look like clickhouse://tables/<datasource>[/<database>[/<table>]]")

			return ctx, true
		}

		datasources, status, err := s.callerDatasources(ctx)
		if err != nil {
			writeAPIError(w, status, err.Error())

			return ctx, true
		}

		if !slices.ContainsFunc(datasources.ClickHouseInfo, func(info types.DatasourceInfo) bool { return info.Name == name }) {
			writeAPIError(w, http.StatusNotFound, fmt.Sprintf("ClickHouse datasource %q is not one you can read; list yours with datasources.list", name))

			return ctx, true
		}

		return clickhouse.WithSchemaQuery(ctx, s.callerClickHouseQuery), false
	case strings.HasPrefix(uri, "datasets://"):
		datasources, status, err := s.callerDatasources(ctx)
		if err != nil {
			writeAPIError(w, status, err.Error())

			return ctx, true
		}

		names := make([]string, 0, len(datasources.ClickHouseInfo))
		for _, info := range datasources.ClickHouseInfo {
			names = append(names, info.Name)
		}

		return datasets.WithReadableDatasources(ctx, names), false
	}

	return ctx, false
}

func (s *service) callerDatasources(ctx context.Context) (proxy.DatasourcesResponse, int, error) {
	var datasources proxy.DatasourcesResponse

	data, status, _, err := s.proxyRequest(ctx, http.MethodGet, "/datasources", nil, nil)
	if err != nil {
		return datasources, status, err
	}

	if status != http.StatusOK {
		return datasources, status, fmt.Errorf("listing your datasources failed (%d): %s", status, strings.TrimSpace(string(data)))
	}

	if err := json.Unmarshal(data, &datasources); err != nil {
		return datasources, http.StatusBadGateway, fmt.Errorf("decoding datasources: %w", err)
	}

	return datasources, http.StatusOK, nil
}

func (s *service) readCallerDatasources(ctx context.Context, w http.ResponseWriter, kind string) {
	datasources, status, err := s.callerDatasources(ctx)
	if err != nil {
		writeAPIError(w, status, err.Error())

		return
	}

	matched := []types.DatasourceInfo{}

	for _, info := range slices.Concat(datasources.ClickHouseInfo, datasources.PrometheusInfo, datasources.BenchmarkoorInfo) {
		if kind == "list" || info.Type == kind {
			matched = append(matched, info)
		}
	}

	writeJSON(w, http.StatusOK, serverapi.DatasourcesResponse{Datasources: matched})
}

func (s *service) callerClickHouseQuery(ctx context.Context, datasource, sql string, params url.Values) ([]byte, error) {
	body, status, _, err := s.proxyDatasourceRequest(
		ctx,
		"clickhouse",
		datasource,
		http.MethodPost,
		"/clickhouse/?"+params.Encode(),
		strings.NewReader(sql),
		http.Header{
			handlers.DatasourceHeader: []string{datasource},
			"Content-Type":            []string{"text/plain"},
		},
	)
	if err != nil {
		return nil, err
	}

	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("query failed (%d): %s", status, strings.TrimSpace(string(body)))
	}

	return body, nil
}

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

	caller.recordUse(r.Context(), false, false)

	result, err := s.agentSearch(caller, agentSearchRequest{Query: r.URL.Query().Get("q")})
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())

		return
	}

	writeJSON(w, http.StatusOK, result)
}

func (s *service) handleHostedOperation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Args map[string]any `json:"args"`
	}

	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeAPIError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body is larger than %d bytes", hostedRequestBodyLimit))
				return
			}

			writeAPIError(w, http.StatusBadRequest, "body must be JSON {\"args\": {...}}")
			return
		}
	}

	caller, ok := hostedAgentCaller(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "not authenticated")

		return
	}

	id := chi.URLParam(r, "operationID")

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
