package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

func (s *service) workflowBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.WorkflowsList, func(ctx context.Context, _ struct{}) (operations.Workflows, error) {
			return workflowCall[operations.Workflows](ctx, s, operations.WorkflowsList.Definition, http.MethodGet, "/workflows", nil)
		}),
		operations.Bind(operations.WorkflowsDispatch, func(ctx context.Context, args operations.WorkflowsDispatchArgs) (operations.WorkflowDispatch, error) {
			return workflowCall[operations.WorkflowDispatch](ctx, s, operations.WorkflowsDispatch.Definition, http.MethodPost, "/workflows/dispatch", args)
		}),
		operations.Bind(operations.WorkflowsRunStatus, func(ctx context.Context, args operations.WorkflowsRunStatusArgs) (operations.WorkflowRun, error) {
			return workflowCall[operations.WorkflowRun](ctx, s, operations.WorkflowsRunStatus.Definition, http.MethodPost, "/workflows/run-status", args)
		}),
	}
}

func workflowCall[R any](ctx context.Context, s *service, def operations.Definition, method, path string, payload any) (R, error) {
	var result R

	if s.proxyService == nil {
		return result, operations.NewError(http.StatusServiceUnavailable, "proxy service is unavailable")
	}

	var body io.Reader

	headers := http.Header{}

	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return result, fmt.Errorf("encoding the %s request: %w", def.ID, err)
		}

		body = bytes.NewReader(encoded)
		headers.Set("Content-Type", "application/json")
	}

	data, status, respHeaders, err := s.proxyRequest(ctx, method, path, body, headers)
	if err != nil {
		return result, operations.NewError(http.StatusBadGateway, fmt.Sprintf("proxy request failed: %v", err))
	}

	switch {
	case status == http.StatusNotFound && !strings.HasPrefix(respHeaders.Get("Content-Type"), "application/json"):
		return result, operations.NewError(http.StatusNotFound, "the proxy has no workflows configured")
	case status < 200 || status >= 300:
		return result, operations.NewError(status, (&operations.Error{Body: data}).Error())
	}

	if def.Effect == operations.Trigger {
		result, err = operations.DecodeTriggerResult[R](def.ID, data)
	} else {
		result, err = operations.DecodeResult[R](data)
	}

	var unread *operations.Unread
	switch {
	case errors.As(err, &unread):
		return result, err
	case err != nil && def.Effect == operations.Trigger:
		return result, operations.NewError(http.StatusBadGateway, fmt.Sprintf(
			"%s ran: the proxy dispatched the workflow, but its answer could not be read (%v); check its runs before dispatching it again", def.ID, err))
	case err != nil:
		return result, operations.NewError(http.StatusBadGateway, fmt.Sprintf("the proxy answered %s with something else: %v", def.ID, err))
	}

	return result, nil
}
