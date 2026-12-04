package hosted

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ethpandaops/panda/pkg/proxy"
	"github.com/ethpandaops/panda/pkg/types"
)

type accessSummary struct {
	Datasources []accessDatasource `json:"datasources"`
	Workflows   []accessWorkflow   `json:"workflows"`
}

type accessDatasource struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type accessWorkflow struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *Service) accessFor(ctx context.Context, principal string) (accessSummary, []permissionInfo) {
	summary := accessSummary{Datasources: []accessDatasource{}, Workflows: []accessWorkflow{}}

	headers, err := s.proxyHeaders(ctx, principal, summaryClientID, summaryGrantID, []string{proxy.ScopeRead})
	if err == nil {
		var ds proxy.DatasourcesResponse
		if err := s.proxyGet(ctx, "/datasources", headers, &ds); err != nil {
			s.log.WithError(err).Warn("Reading datasources for the consent page failed")
		}

		for _, list := range [][]types.DatasourceInfo{ds.ClickHouseInfo, ds.PrometheusInfo, ds.LokiInfo, ds.BenchmarkoorInfo} {
			for _, info := range list {
				summary.Datasources = append(summary.Datasources, accessDatasource{Type: info.Type, Name: info.Name, Description: firstLine(info.Description)})
			}
		}

		var wf struct {
			Workflows []struct {
				ID          string `json:"id"`
				Description string `json:"description"`
			} `json:"workflows"`
		}

		if dispatchable, err := s.proxyHeaders(ctx, principal, summaryClientID, summaryGrantID, []string{proxy.ScopeTrigger}); err != nil {
			s.log.WithError(err).Debug("No upstream token for the consent page's workflows")
		} else if err := s.proxyGet(ctx, "/workflows", dispatchable, &wf); err != nil {
			s.log.WithError(err).Debug("Reading workflows for the consent page failed")
		}

		for _, w := range wf.Workflows {
			summary.Workflows = append(summary.Workflows, accessWorkflow{ID: w.ID, Name: firstNonEmpty(w.Description, w.ID)})
		}
	} else {
		s.log.WithError(err).Warn("No upstream token for the consent page")
	}

	read := permissionInfo{
		ID: "read", Label: "Read data",
		Description: "Query ClickHouse, Prometheus and the explorers, and read docs and workflow status.",
		Default:     true, Available: len(summary.Datasources) > 0,
	}
	if !read.Available {
		read.UnavailableReason = "Your account has no datasources."
	}

	trigger := permissionInfo{
		ID: "trigger", Label: "Start workflows",
		Description: "Start the GitHub workflows you are allowed to run.",
		Available:   len(summary.Workflows) > 0,
	}
	if !trigger.Available {
		trigger.UnavailableReason = "Your account can't start any workflows."
	}

	return summary, []permissionInfo{read, trigger}
}

func (s *Service) proxyGet(ctx context.Context, path string, headers http.Header, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.proxyURL+path, nil)
	if err != nil {
		return err
	}

	req.Header = headers.Clone()

	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: status %d", path, resp.StatusCode)
	}

	return json.NewDecoder(resp.Body).Decode(v)
}

func firstLine(s string) string {
	for i, r := range s {
		if r == '\n' {
			return s[:i]
		}
	}

	return s
}
