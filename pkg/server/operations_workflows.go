package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

func (s *service) workflowBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.WorkflowsList, func(ctx context.Context, _ struct{}) (operations.Media, error) {
			return s.workflowCall(ctx, http.MethodGet, "/workflows", nil)
		}),
		operations.Bind(operations.WorkflowsDispatch, func(ctx context.Context, args operations.WorkflowsDispatchArgs) (operations.Media, error) {
			return s.workflowCall(ctx, http.MethodPost, "/workflows/dispatch", args)
		}),
		operations.Bind(operations.WorkflowsRunStatus, func(ctx context.Context, args operations.WorkflowsRunStatusArgs) (operations.Media, error) {
			return s.workflowCall(ctx, http.MethodPost, "/workflows/run-status", args)
		}),
	}
}

func (s *service) workflowCall(ctx context.Context, method, path string, payload any) (operations.Media, error) {
	if s.proxyService == nil {
		return operations.Media{}, operations.NewError(http.StatusServiceUnavailable, "proxy service is unavailable")
	}

	var body io.Reader

	headers := http.Header{}

	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return operations.Media{}, fmt.Errorf("encoding the workflow request: %w", err)
		}

		body = bytes.NewReader(encoded)
		headers.Set("Content-Type", "application/json")
	}

	data, status, respHeaders, err := s.proxyRequest(ctx, method, path, body, headers)

	switch {
	case err != nil:
		return operations.Media{}, operations.NewError(http.StatusBadGateway, fmt.Sprintf("proxy request failed: %v", err))
	case status == http.StatusNotFound && !strings.HasPrefix(respHeaders.Get("Content-Type"), "application/json"):
		return operations.Media{}, operations.NewError(http.StatusNotFound, "the proxy has no workflows configured")
	case status < 200 || status >= 300:
		return operations.Media{}, upstreamError(status, data)
	}

	return operations.JSON(data), nil
}
