package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/attribution"
	"github.com/ethpandaops/panda/pkg/module"
	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/serverapi"
	"github.com/ethpandaops/panda/pkg/types"
)

func (s *service) mountAPIRoutes(r chi.Router) {
	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/datasources", s.handleAPIDatasources)
		r.Get("/proxy/auth", s.handleAPIProxyAuthMetadata)
		r.Get("/infrastructure", s.handleAPIInfrastructure)
		r.Get("/auth/status", s.handleAuthStatus)
		r.Post("/auth/login", s.handleAuthLogin)
		r.Get("/auth/login", s.handleAuthLoginState)
		r.Post("/auth/logout", s.handleAuthLogout)
		r.Get("/search/examples", s.handleAPISearchExamples)
		r.Get("/search/runbooks", s.handleAPISearchRunbooks)
		r.Get("/search/eips", s.handleAPISearchEIPs)
		r.Get("/search/consensus-specs", s.handleAPISearchSpecs)
		r.Get("/resources", s.handleAPIListResources)
		r.Get("/resources/read", s.handleAPIReadResource)
		r.Post("/build/trigger", s.handleAPIBuildTrigger)
		r.Post("/build/status", s.handleAPIBuildStatus)
		r.Get("/workflows", s.handleAPIWorkflowList)
		r.Post("/workflows/dispatch", s.handleAPIWorkflowDispatch)
		r.Post("/workflows/run-status", s.handleAPIWorkflowRunStatus)
		r.HandleFunc("/operations/{operationID}", s.handleAPIOperation)
		if !s.cfg.UploadsEnabled() {
			// Explicit refusal (not a bare 404) so `panda upload` explains itself.
			r.HandleFunc("/uploads", s.handleUploadsDisabled)
			r.HandleFunc("/uploads/*", s.handleUploadsDisabled)
		} else {
			r.Post("/uploads", s.handleUpload)
			r.Post("/uploads/publish", s.handleUploadPublish)
			r.Delete("/uploads/published", s.handleUploadDeletePublished)
		}
	})
}

// attributionMiddleware lifts the caller attribution header into the
// request context; proxy-bound requests forward it for audit.
func attributionMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v := r.Header.Get(attribution.Header); v != "" {
			r = r.WithContext(attribution.WithValue(r.Context(), v))
		}

		next.ServeHTTP(w, r)
	})
}

func (s *service) handleAPIProxyAuthMetadata(w http.ResponseWriter, _ *http.Request) {
	if s.proxyAuthMetadata == nil {
		writeJSON(w, http.StatusOK, serverapi.ProxyAuthMetadataResponse{})
		return
	}

	writeJSON(w, http.StatusOK, s.proxyAuthMetadata)
}

// handleAPIInfrastructure joins every proxy's GET /infrastructure, asked as
// the caller. A proxy without the route is skipped; any other failure fails
// the request, so the client never mistakes part of the list for all of it.
// A proxy's list that isn't valid is left out, and entries that more than one
// proxy lists are dropped.
func (s *service) handleAPIInfrastructure(w http.ResponseWriter, r *http.Request) {
	var (
		lists [][]access.Entry
		total int
	)

	for _, route := range s.proxyRoutes() {
		data, status, _, err := s.proxyRequestWithService(r.Context(), route.Client, http.MethodGet, "/infrastructure", nil, nil)
		if err == nil && status == http.StatusNotFound {
			continue
		}

		if err == nil && status != http.StatusOK {
			err = fmt.Errorf("status %d", status)
		}

		var listed proxy.InfrastructureResponse
		if err == nil {
			err = json.Unmarshal(data, &listed)
		}

		if err != nil {
			s.log.WithError(err).WithField("proxy", route.Name).Debug("Listing infrastructure access failed")
			writeAPIError(w, http.StatusBadGateway, fmt.Sprintf("proxy %q could not list your infrastructure access: %v", route.Name, err))

			return
		}

		if err := access.Validate(listed.Access); err != nil {
			s.log.WithError(err).WithField("proxy", route.Name).Warn("Leaving out a proxy's infrastructure access list that is not valid")

			continue
		}

		lists = append(lists, listed.Access)
		total += len(listed.Access)
	}

	entries := access.Join(lists...)
	if len(entries) < total {
		s.log.WithField("dropped", total-len(entries)).Warn("Dropped infrastructure access entries that more than one proxy lists")
	}

	writeJSON(w, http.StatusOK, serverapi.InfrastructureResponse{Access: entries})
}

func (s *service) handleAPIDatasources(w http.ResponseWriter, r *http.Request) {
	view, err := s.view(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}

	all := view.datasources
	if filterType := strings.TrimSpace(r.URL.Query().Get("type")); filterType != "" {
		all = view.ofType(filterType)
	}

	if all == nil {
		all = []types.DatasourceInfo{}
	}

	writeJSON(w, http.StatusOK, serverapi.DatasourcesResponse{Datasources: all})
}

func (s *service) handleAPISearchExamples(w http.ResponseWriter, r *http.Request) {
	if s.searchService == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "search service is unavailable")
		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("query"))
	if query == "" {
		writeAPIError(w, http.StatusBadRequest, "query is required")
		return
	}

	limit, err := parseOptionalInt(r, "limit")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	resp, err := s.searchService.SearchExamples(query, r.URL.Query().Get("category"), r.URL.Query().Get("dataset"), limit)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *service) handleAPISearchRunbooks(w http.ResponseWriter, r *http.Request) {
	if s.searchService == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "search service is unavailable")
		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("query"))
	if query == "" {
		writeAPIError(w, http.StatusBadRequest, "query is required")
		return
	}

	limit, err := parseOptionalInt(r, "limit")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	resp, err := s.searchService.SearchRunbooks(query, r.URL.Query().Get("tag"), limit)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *service) handleAPISearchEIPs(w http.ResponseWriter, r *http.Request) {
	if s.searchService == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "search service is unavailable")
		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("query"))
	if query == "" {
		writeAPIError(w, http.StatusBadRequest, "query is required")
		return
	}

	limit, err := parseOptionalInt(r, "limit")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	q := r.URL.Query()

	resp, err := s.searchService.SearchEIPs(query, q.Get("status"), q.Get("category"), q.Get("type"), limit)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *service) handleAPISearchSpecs(w http.ResponseWriter, r *http.Request) {
	if s.searchService == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "search service is unavailable")
		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("query"))
	if query == "" {
		writeAPIError(w, http.StatusBadRequest, "query is required")
		return
	}

	limit, err := parseOptionalInt(r, "limit")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	resp, err := s.searchService.SearchSpecs(query, r.URL.Query().Get("fork"), limit)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *service) handleAPIListResources(w http.ResponseWriter, _ *http.Request) {
	if s.resourceRegistry == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "resource registry is unavailable")
		return
	}

	static := s.resourceRegistry.ListStatic()
	resources := make([]serverapi.ResourceInfo, 0, len(static))

	for _, res := range static {
		resources = append(resources, serverapi.ResourceInfo{
			URI:         res.URI,
			Name:        res.Name,
			Description: res.Description,
			MIMEType:    res.MIMEType,
		})
	}

	templates := s.resourceRegistry.ListTemplates()
	templateInfos := make([]serverapi.ResourceTemplateInfo, 0, len(templates))

	for _, tmpl := range templates {
		uriTemplate := ""
		if tmpl.URITemplate != nil {
			uriTemplate = tmpl.URITemplate.Raw()
		}

		templateInfos = append(templateInfos, serverapi.ResourceTemplateInfo{
			URITemplate: uriTemplate,
			Name:        tmpl.Name,
			Description: tmpl.Description,
			MIMEType:    tmpl.MIMEType,
		})
	}

	writeJSON(w, http.StatusOK, serverapi.ListResourcesResponse{
		Resources: resources,
		Templates: templateInfos,
	})
}

func (s *service) handleAPIReadResource(w http.ResponseWriter, r *http.Request) {
	uri := strings.TrimSpace(r.URL.Query().Get("uri"))
	if uri == "" {
		writeAPIError(w, http.StatusBadRequest, "uri is required")
		return
	}

	content, mimeType, err := s.resourceRegistry.Read(r.Context(), uri)
	if err != nil {
		// On a miss, attach ranked path candidates so the caller can resolve the
		// right path instead of dead-ending on "unknown resource URI".
		writeJSON(w, http.StatusBadRequest, serverapi.ReadResourceError{
			Error:      err.Error(),
			Candidates: s.resolveResources(uri, defaultResolveLimit),
		})

		return
	}

	if mimeType == "" {
		mimeType = "text/plain; charset=utf-8"
	}

	w.Header().Set("Content-Type", mimeType)
	_, _ = io.WriteString(w, content)
}

func (s *service) handleAPIOperation(w http.ResponseWriter, r *http.Request) {
	if s.proxyService == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "proxy service is unavailable")
		return
	}

	operationID := chi.URLParam(r, "operationID")
	if strings.TrimSpace(operationID) == "" {
		writeAPIError(w, http.StatusBadRequest, "operationID is required")
		return
	}

	if moduleName := operationExtensionName(operationID); moduleName != "" &&
		s.moduleRegistry != nil &&
		s.moduleRegistry.Get(moduleName) != nil {
		ext := s.moduleRegistry.Get(moduleName)
		if enabledAware, ok := ext.(module.EnabledAware); ok && !enabledAware.Enabled() {
			writeAPIError(w, http.StatusNotFound, fmt.Sprintf("module %q is not enabled", moduleName))
			return
		}

		if !s.moduleRegistry.IsInitialized(moduleName) {
			writeAPIError(w, http.StatusNotFound, fmt.Sprintf("module %q is not enabled", moduleName))
			return
		}
	}

	if !s.dispatchOperation(operationID, w, r) {
		writeAPIError(w, http.StatusNotFound, fmt.Sprintf("unknown operation %q", operationID))
		return
	}
}

// imageBuildWorkflow is the github.workflows id `panda build` dispatches
// through. Proxies without it are served by the legacy /github route.
const imageBuildWorkflow = "client-image-build"

func (s *service) handleAPIBuildTrigger(w http.ResponseWriter, r *http.Request) {
	if s.proxyService == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "proxy service is unavailable")
		return
	}

	var req serverapi.BuildTriggerRequest
	if err := decodeJSON(r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	if strings.TrimSpace(req.Client) == "" {
		writeAPIError(w, http.StatusBadRequest, "client is required")
		return
	}

	workflow := fmt.Sprintf("build-push-%s.yml", req.Client)

	inputs := make(map[string]string)
	if req.Repository != "" {
		inputs["repository"] = req.Repository
	}
	if req.Ref != "" {
		inputs["ref"] = req.Ref
	}
	if req.DockerTag != "" {
		inputs["docker_tag"] = req.DockerTag
	}

	dispatchInputs := map[string]string{"client": req.Client}
	for name, value := range inputs {
		dispatchInputs[name] = value
	}

	data, status, err := s.proxyJSON(r, "/workflows/dispatch", map[string]any{
		"workflow": imageBuildWorkflow,
		"inputs":   dispatchInputs,
	})
	if err == nil && status == http.StatusNotFound {
		data, status, err = s.proxyJSON(r, "/github/actions/trigger", map[string]any{
			"repository": "ethpandaops/eth-client-docker-image-builder",
			"workflow":   workflow,
			"ref":        "master",
			"inputs":     inputs,
		})
	}

	if err != nil {
		writeAPIError(w, http.StatusBadGateway, fmt.Sprintf("proxy request failed: %v", err))
		return
	}

	if status < 200 || status >= 300 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(data)

		return
	}

	var proxyResp struct {
		WorkflowURL string `json:"workflow_url"`
		RunID       int64  `json:"run_id"`
		RunURL      string `json:"run_url"`
	}
	if err := json.Unmarshal(data, &proxyResp); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "failed to decode proxy response")
		return
	}

	writeJSON(w, http.StatusOK, serverapi.BuildTriggerResponse{
		WorkflowURL: proxyResp.WorkflowURL,
		Client:      req.Client,
		Workflow:    workflow,
		RunID:       proxyResp.RunID,
		RunURL:      proxyResp.RunURL,
	})
}

func (s *service) handleAPIBuildStatus(w http.ResponseWriter, r *http.Request) {
	if s.proxyService == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "proxy service is unavailable")
		return
	}

	var req serverapi.BuildStatusRequest
	if err := decodeJSON(r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.RunID == 0 {
		writeAPIError(w, http.StatusBadRequest, "run_id is required")
		return
	}

	data, status, err := s.proxyJSON(r, "/workflows/run-status", map[string]any{
		"workflow": imageBuildWorkflow,
		"run_id":   req.RunID,
	})
	if err == nil && status == http.StatusNotFound && !strings.Contains(string(data), "is not a run of workflow") {
		data, status, err = s.proxyJSON(r, "/github/actions/run-status", map[string]any{
			"repository": "ethpandaops/eth-client-docker-image-builder",
			"run_id":     req.RunID,
		})
	}

	if err != nil {
		writeAPIError(w, http.StatusBadGateway, fmt.Sprintf("proxy request failed: %v", err))
		return
	}

	if status < 200 || status >= 300 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(data)

		return
	}

	var proxyResp serverapi.BuildStatusResponse
	if err := json.Unmarshal(data, &proxyResp); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "failed to decode proxy response")
		return
	}

	writeJSON(w, http.StatusOK, proxyResp)
}

func (s *service) proxyJSON(r *http.Request, path string, payload any) ([]byte, int, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, err
	}

	data, status, _, err := s.proxyRequest(
		r.Context(),
		http.MethodPost,
		path,
		bytes.NewReader(body),
		http.Header{"Content-Type": []string{"application/json"}},
	)

	return data, status, err
}

func (s *service) proxyRequest(
	ctx context.Context,
	method string,
	requestPath string,
	body io.Reader,
	headers http.Header,
) ([]byte, int, http.Header, error) {
	proxySvc, err := s.primaryProxyService()
	if err != nil {
		return nil, http.StatusServiceUnavailable, nil, err
	}

	return s.proxyRequestWithService(ctx, proxySvc, method, requestPath, body, headers)
}

func (s *service) proxyDatasourceRequest(
	ctx context.Context,
	datasourceType string,
	datasourceName string,
	method string,
	requestPath string,
	body io.Reader,
	headers http.Header,
) ([]byte, int, http.Header, error) {
	proxySvc, status, err := s.proxyServiceForDatasource(ctx, datasourceType, datasourceName)
	if err != nil {
		return nil, status, nil, err
	}

	return s.proxyRequestWithService(ctx, proxySvc, method, requestPath, body, headers)
}

func (s *service) proxyRequestWithService(
	ctx context.Context,
	proxySvc proxy.Service,
	method string,
	requestPath string,
	body io.Reader,
	headers http.Header,
) ([]byte, int, http.Header, error) {
	if s.proxyService == nil {
		return nil, http.StatusServiceUnavailable, nil, fmt.Errorf("proxy service is unavailable")
	}

	if proxySvc == nil {
		return nil, http.StatusServiceUnavailable, nil, fmt.Errorf("proxy service is unavailable")
	}

	baseURL := strings.TrimRight(proxySvc.URL(), "/")
	if baseURL == "" {
		return nil, http.StatusServiceUnavailable, nil, fmt.Errorf("proxy URL is unavailable")
	}

	delegated := s.delegatedHeaders != nil

	audience, accepts := s.delegationAudiences[baseURL]
	if delegated && !accepts {
		return nil, http.StatusForbidden, nil, fmt.Errorf("this proxy does not accept agents")
	}

	targetURL := baseURL + requestPath

	// Buffer the body so the request can be replayed on an auth retry.
	var bodyBytes []byte
	if body != nil {
		buffered, err := io.ReadAll(body)
		if err != nil {
			return nil, http.StatusInternalServerError, nil, fmt.Errorf("reading proxy request body: %w", err)
		}

		bodyBytes = buffered
	}

	defer proxySvc.RevokeToken()

	client := *s.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	send := func() ([]byte, int, http.Header, error) {
		var reqBody io.Reader
		if bodyBytes != nil {
			reqBody = bytes.NewReader(bodyBytes)
		}

		reqCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		req, err := http.NewRequestWithContext(reqCtx, method, targetURL, reqBody)
		if err != nil {
			return nil, http.StatusInternalServerError, nil, fmt.Errorf("creating proxy request: %w", err)
		}

		for key, values := range headers {
			for _, value := range values {
				req.Header.Add(key, value)
			}
		}
		req.Header.Del("Authorization")
		req.Header.Del(proxy.DelegationHeader)

		if v := attribution.FromContext(ctx); v != "" {
			req.Header.Set(attribution.Header, v)
		}

		if delegated {
			headers, err := s.delegatedHeaders(ctx, audience)
			if err != nil {
				return nil, http.StatusUnauthorized, nil, err
			}

			for key, values := range headers {
				req.Header[key] = values
			}
		} else if token := proxySvc.RegisterToken(); token != "" && token != proxy.NoAuthToken {
			req.Header.Set("Authorization", "Bearer "+token)
		}

		resp, err := client.Do(req)
		if err != nil {
			return nil, http.StatusBadGateway, nil, err
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.StatusCode != http.StatusNotModified {
			return nil, http.StatusBadGateway, nil, fmt.Errorf("proxy answered with redirect %d; redirects are not followed", resp.StatusCode)
		}

		var respBody io.Reader = resp.Body
		if delegated {
			respBody = io.LimitReader(resp.Body, hostedProxyResponseLimit+1)
		}

		data, err := io.ReadAll(respBody)
		if err != nil {
			return nil, resp.StatusCode, resp.Header.Clone(), fmt.Errorf("reading proxy response: %w", err)
		}

		if delegated && len(data) > hostedProxyResponseLimit {
			return nil, http.StatusBadGateway, nil, fmt.Errorf("result too large: more than %d bytes; narrow the query or add LIMIT", hostedProxyResponseLimit)
		}

		return data, resp.StatusCode, resp.Header.Clone(), nil
	}

	data, status, header, err := send()
	if err != nil {
		return data, status, header, err
	}

	// One invalidate-and-retry on auth rejection covers a token revoked
	// server-side before the local refresh buffer kicks in.
	if !delegated && proxyRejectedCredentials(requestPath, status, header, data) {
		proxySvc.Invalidate()

		return send()
	}

	return data, status, header, nil
}

// proxyRejectedCredentials reports a rejection of the caller's credentials. On
// the /devnet relay a 401 or 403 is usually the devnet service's own answer
// relayed through the proxy (an anonymous write, say), which a fresh proxy
// token does not change: there only the proxy's authenticators (401 with an
// RFC 6750 invalid_token challenge) and its authorizer (403 "forbidden: ...")
// count.
func proxyRejectedCredentials(requestPath string, status int, header http.Header, body []byte) bool {
	if !strings.HasPrefix(requestPath, "/devnet/") {
		return status == http.StatusUnauthorized || status == http.StatusForbidden
	}

	switch status {
	case http.StatusUnauthorized:
		return strings.Contains(header.Get("WWW-Authenticate"), `error="invalid_token"`)
	case http.StatusForbidden:
		return bytes.HasPrefix(body, []byte("forbidden:"))
	default:
		return false
	}
}

func (s *service) primaryProxyService() (proxy.Service, error) {
	if s.proxyService == nil {
		return nil, fmt.Errorf("proxy service is unavailable")
	}

	if router, ok := s.proxyService.(proxy.Router); ok {
		primary := router.Primary()
		if primary == nil {
			return nil, fmt.Errorf("primary proxy is unavailable")
		}

		return primary, nil
	}

	return s.proxyService, nil
}

func (s *service) proxyServiceForDatasource(ctx context.Context, datasourceType, datasourceName string) (proxy.Service, int, error) {
	datasourceType = strings.TrimSpace(datasourceType)
	datasourceName = strings.TrimSpace(datasourceName)
	if datasourceType == "" || datasourceName == "" {
		return nil, http.StatusBadRequest, fmt.Errorf("datasource type and name are required")
	}

	view, err := s.view(ctx)
	if err != nil {
		return nil, http.StatusBadGateway, err
	}

	owner, ok := view.owner(datasourceType, datasourceName)
	if !ok {
		return nil, http.StatusNotFound, fmt.Errorf("%s datasource %q not found", datasourceType, datasourceName)
	}

	return owner, http.StatusOK, nil
}

func parseOptionalInt(r *http.Request, key string) (int, error) {
	value := strings.TrimSpace(r.URL.Query().Get(key))
	if value == "" {
		return 0, nil
	}

	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", key)
	}

	return parsed, nil
}

func decodeJSON(r *http.Request, dst any) error {
	defer func() { _ = r.Body.Close() }()

	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("decoding request body: %w", err)
	}

	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAPIError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func operationExtensionName(operationID string) string {
	prefix, _, ok := strings.Cut(operationID, ".")
	if !ok {
		return ""
	}

	return strings.TrimSpace(prefix)
}
