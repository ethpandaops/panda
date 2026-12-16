package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ethpandaops/panda/pkg/serverapi"
)

func (s *service) handleAPIWorkflowList(w http.ResponseWriter, r *http.Request) {
	s.forwardWorkflowRequest(w, r, http.MethodGet, "/workflows", nil)
}

// maxWorkflowRequestBytes matches the proxy's cap on workflow requests.
const maxWorkflowRequestBytes = 256 << 10

func (s *service) handleAPIWorkflowDispatch(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkflowRequestBytes)

	var req serverapi.WorkflowDispatchRequest
	if err := decodeJSON(r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.forwardWorkflowRequest(w, r, http.MethodPost, "/workflows/dispatch", req)
}

func (s *service) handleAPIWorkflowRunStatus(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkflowRequestBytes)

	var req serverapi.WorkflowRunStatusRequest
	if err := decodeJSON(r, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.forwardWorkflowRequest(w, r, http.MethodPost, "/workflows/run-status", req)
}

// forwardWorkflowRequest relays a workflows request to the proxy, which
// authorizes it, and returns the proxy's response unchanged.
func (s *service) forwardWorkflowRequest(w http.ResponseWriter, r *http.Request, method, path string, payload any) {
	if s.proxyService == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "proxy service is unavailable")
		return
	}

	var body io.Reader

	headers := http.Header{}

	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "failed to marshal proxy request")
			return
		}

		body = bytes.NewReader(encoded)
		headers.Set("Content-Type", "application/json")
	}

	data, status, respHeaders, err := s.proxyRequest(r.Context(), method, path, body, headers)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, fmt.Sprintf("proxy request failed: %v", err))
		return
	}

	contentType := respHeaders.Get("Content-Type")
	if status == http.StatusNotFound && !strings.HasPrefix(contentType, "application/json") {
		writeAPIError(w, http.StatusNotFound, "the proxy has no workflows configured")
		return
	}

	writePassthroughResponse(w, status, contentType, data)
}
