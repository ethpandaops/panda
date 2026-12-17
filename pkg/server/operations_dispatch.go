package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"

	"github.com/ethpandaops/panda/modules/devnet"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy/handlers"
)

type legacyOperation = operations.Operation[operations.Body, operations.Media]

func (s *service) operationBindings() []operations.Binding {
	return slices.Concat(
		s.agentRouteBindings(),
		s.clickHouseBindings(),
		s.prometheusBindings(),
		s.doraBindings(),
		s.forkyBindings(),
		s.ethNodeBindings(),
		s.cbtBindings(),
		s.benchmarkoorBindings(),
		s.devnetBindings(),
		s.tracoorBindings(),
		s.specsBindings(),
		s.blockArchiveBindings(),
		s.networkBindings(),
		s.evmBindings(),
	)
}

func declaredOperations() []operations.Definition {
	return slices.Concat(operations.Declared(), devnet.Definitions())
}

func (s *service) operationRegistry() (*operations.Registry, error) {
	s.registryOnce.Do(func() {
		s.registry, s.registryErr = operations.NewRegistry(declaredOperations(), s.operationBindings())
	})

	return s.registry, s.registryErr
}

func bindHandler(op *legacyOperation, handle http.HandlerFunc) operations.Binding {
	return operations.Bind(op, func(ctx context.Context, body operations.Body) (operations.Media, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
		if err != nil {
			return operations.Media{}, err
		}

		rec := httptest.NewRecorder()
		handle(rec, req)

		return recordedResult(rec)
	})
}

func bindAgentRoute(op *legacyOperation, run func(s *service, r *http.Request, args map[string]any) (*httptest.ResponseRecorder, error), s *service) operations.Binding {
	return operations.Bind(op, func(ctx context.Context, body operations.Body) (operations.Media, error) {
		var request operations.Request
		if err := decodeJSONNumbers(bytes.NewReader(body), &request); err != nil {
			return operations.Media{}, err
		}

		if request.Args == nil {
			request.Args = map[string]any{}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
		if err != nil {
			return operations.Media{}, err
		}

		rec, err := run(s, req, request.Args)
		if err != nil {
			return operations.Media{}, err
		}

		return recordedResult(rec)
	})
}

func recordedResult(rec *httptest.ResponseRecorder) (operations.Media, error) {
	header := rec.Header().Clone()
	contentType := header.Get("Content-Type")
	header.Del("Content-Type")

	if rec.Code >= http.StatusBadRequest {
		return operations.Media{}, &operations.Error{Status: rec.Code, ContentType: contentType, Header: header, Body: rec.Body.Bytes()}
	}

	return operations.Media{Status: rec.Code, ContentType: contentType, Header: header, Body: rec.Body}, nil
}

var operationsWithOwnRoutes = map[string]string{
	operations.DatasourcesList.ID:    "/api/v1/datasources",
	operations.ResourcesList.ID:      "/api/v1/resources",
	operations.ResourcesRead.ID:      "/api/v1/resources/read",
	operations.WorkflowsList.ID:      "/api/v1/workflows",
	operations.WorkflowsRunStatus.ID: "/api/v1/workflows/run-status",
	operations.WorkflowsDispatch.ID:  "/api/v1/workflows/dispatch",
	operations.UploadsCreate.ID:      "/api/v1/uploads",
}

func (s *service) agentRouteBindings() []operations.Binding {
	return []operations.Binding{
		bindAgentRoute(operations.DatasourcesList, runDatasourceList, s),
		bindAgentRoute(operations.ResourcesList, runResourceList, s),
		bindAgentRoute(operations.ResourcesRead, runResourceRead, s),
		bindAgentRoute(operations.WorkflowsList, runWorkflowList, s),
		bindAgentRoute(operations.WorkflowsRunStatus, runWorkflowStatus, s),
		bindAgentRoute(operations.WorkflowsDispatch, runWorkflowDispatch, s),
		bindAgentRoute(operations.UploadsCreate, runUploadCreate, s),
	}
}

func (s *service) serveOperation(operationID string, w http.ResponseWriter, r *http.Request) bool {
	registry, err := s.operationRegistry()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())

		return true
	}

	def, ok := registry.Definition(operationID)
	if !ok {
		return false
	}

	if _, ok := operationsWithOwnRoutes[operationID]; ok {
		return false
	}

	if def.Effect == operations.Trigger && r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeAPIError(w, http.StatusMethodNotAllowed, operationID+" changes something and takes POST")

		return true
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid request body: "+err.Error())

		return true
	}

	media, err := s.execute(r.Context(), operationID, body)
	writeOperationResult(w, media, err)

	return true
}

func (s *service) execute(ctx context.Context, id string, body operations.Body) (operations.Media, error) {
	auth, ok := authorityFrom(ctx)
	if !ok {
		return operations.Media{}, operations.NewError(http.StatusUnauthorized, errNoAuthority.Error())
	}

	registry, err := s.operationRegistry()
	if err != nil {
		return operations.Media{}, err
	}

	def, ok := registry.Definition(id)
	if !ok {
		return operations.Media{}, operations.NewError(http.StatusNotFound, fmt.Sprintf("unknown operation %q", id))
	}

	var request operations.Request
	if auth.kind != principalOperator {
		if err := decodeJSONNumbers(bytes.NewReader(body), &request); err != nil {
			return operations.Media{}, operations.NewError(http.StatusBadRequest, "invalid request body: "+err.Error())
		}
	}

	if status, reason := auth.refusal(def, request.Args); status != 0 {
		return operations.Media{}, operations.NewError(status, reason)
	}

	return registry.Execute(ctx, id, body)
}

func writeOperationResult(w http.ResponseWriter, media operations.Media, err error) {
	var failed *operations.Error

	switch {
	case errors.As(err, &failed):
		copyHeader(w.Header(), failed.Header)
		writePassthroughResponse(w, failed.Status, failed.ContentType, failed.Body)
	case err != nil:
		writeAPIError(w, http.StatusInternalServerError, err.Error())
	default:
		status := media.Status
		if status == 0 {
			status = http.StatusOK
		}

		copyHeader(w.Header(), media.Header)

		if media.ContentType != "" {
			w.Header().Set("Content-Type", media.ContentType)
		}

		w.WriteHeader(status)

		if media.Body != nil {
			_, _ = io.Copy(w, media.Body)
		}
	}
}

func (s *service) proxyPassthroughGet(
	w http.ResponseWriter,
	r *http.Request,
	datasourceType string,
	path string,
	params url.Values,
	datasource string,
) {
	requestPath := path
	if len(params) > 0 {
		requestPath += "?" + params.Encode()
	}

	body, status, headers, err := s.proxyDatasourceRequest(
		r.Context(),
		datasourceType,
		datasource,
		http.MethodGet,
		requestPath,
		nil,
		http.Header{handlers.DatasourceHeader: []string{datasource}},
	)
	if err != nil {
		writeAPIError(w, status, err.Error())
		return
	}

	if status < 200 || status >= 300 {
		writeAPIError(w, status, strings.TrimSpace(string(body)))
		return
	}

	writePassthroughResponse(w, http.StatusOK, headers.Get("Content-Type"), body)
}

func copyHeader(dst, src http.Header) {
	for name, values := range src {
		dst[name] = slices.Clone(values)
	}
}
