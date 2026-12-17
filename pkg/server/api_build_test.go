package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/proxy"
)

type pathTransport struct {
	mu        sync.Mutex
	responses map[string]*http.Response
	paths     []string
	bodies    []map[string]any
}

func (p *pathTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	var body map[string]any
	if req.Body != nil {
		_ = json.NewDecoder(req.Body).Decode(&body)
	}

	p.paths = append(p.paths, req.URL.Path)
	p.bodies = append(p.bodies, body)

	resp, ok := p.responses[req.URL.Path]
	if !ok {
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("404 page not found")), Header: http.Header{"Content-Type": {"text/plain"}}}, nil
	}

	return resp, nil
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": {"application/json"}}}
}

func TestBuildTriggerUsesWorkflowAllowlist(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name       string
		responses  map[string]*http.Response
		wantStatus int
		wantPaths  []string
	}{
		{
			name:       "allowlisted route",
			responses:  map[string]*http.Response{"/workflows/dispatch": jsonResponse(http.StatusOK, `{"workflow_url":"u","run_id":5,"run_url":"r"}`)},
			wantStatus: http.StatusOK,
			wantPaths:  []string{"/workflows/dispatch"},
		},
		{
			name:       "forbidden does not fall back",
			responses:  map[string]*http.Response{"/workflows/dispatch": jsonResponse(http.StatusForbidden, `{"error":"workflow \"client-image-build\" is not available to you"}`)},
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "proxy without the route falls back",
			responses:  map[string]*http.Response{"/github/actions/trigger": jsonResponse(http.StatusOK, `{"workflow_url":"u","run_id":6}`)},
			wantStatus: http.StatusOK,
			wantPaths:  []string{"/workflows/dispatch", "/github/actions/trigger"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			transport := &pathTransport{responses: tt.responses}
			svc := testRoutingService(t, transport, []proxy.ClientRoute{{
				Name:   "hosted",
				Client: &routingProxyClient{url: "https://hosted.proxy", token: "token"},
			}})

			rec := httptest.NewRecorder()
			svc.handleAPIBuildTrigger(rec, asOperatorRequest(httptest.NewRequest(http.MethodPost, "/api/v1/build/trigger",
				strings.NewReader(`{"client":"geth","ref":"main","docker_tag":"t"}`))))

			require.Equal(t, tt.wantStatus, rec.Code, rec.Body.String())

			if tt.wantPaths != nil {
				assert.Equal(t, tt.wantPaths, transport.paths)
			} else {
				assert.NotContains(t, transport.paths, "/github/actions/trigger")
			}
			assert.Equal(t, map[string]any{
				"workflow": "client-image-build",
				"inputs":   map[string]any{"client": "geth", "ref": "main", "docker_tag": "t"},
			}, transport.bodies[0])
		})
	}
}
