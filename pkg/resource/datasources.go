package resource

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/types"
)

// DatasourcesJSONResponse is the JSON response for datasources resources.
type DatasourcesJSONResponse struct {
	Datasources []types.DatasourceInfo `json:"datasources"`
}

// RegisterDatasourcesResources registers the datasources:// resources
// with the registry.
func RegisterDatasourcesResources(
	log logrus.FieldLogger,
	reg Registry,
	datasources func(ctx context.Context) ([]types.DatasourceInfo, error),
) {
	log = log.WithField("resource", "datasources")

	// datasources://list - all datasources
	reg.RegisterStatic(StaticResource{
		Resource: mcp.NewResource(
			"datasources://list",
			"All Datasources",
			mcp.WithResourceDescription("Every datasource you can query"),
			mcp.WithMIMEType("application/json"),
			mcp.WithAnnotations([]mcp.Role{mcp.RoleAssistant}, 0.8, ""),
		),
		Handler: createDatasourcesHandler(datasources, ""),
	})

	// datasources://clickhouse
	reg.RegisterStatic(StaticResource{
		Resource: mcp.NewResource(
			"datasources://clickhouse",
			"ClickHouse Datasources",
			mcp.WithResourceDescription("ClickHouse datasources you can query for blockchain data"),
			mcp.WithMIMEType("application/json"),
			mcp.WithAnnotations([]mcp.Role{mcp.RoleAssistant}, 0.7, ""),
		),
		Handler: createDatasourcesHandler(datasources, "clickhouse"),
	})

	// datasources://prometheus
	reg.RegisterStatic(StaticResource{
		Resource: mcp.NewResource(
			"datasources://prometheus",
			"Prometheus Datasources",
			mcp.WithResourceDescription("Prometheus datasources you can query for metrics"),
			mcp.WithMIMEType("application/json"),
			mcp.WithAnnotations([]mcp.Role{mcp.RoleAssistant}, 0.7, ""),
		),
		Handler: createDatasourcesHandler(datasources, "prometheus"),
	})

	log.Debug("Registered datasources resources")
}

func createDatasourcesHandler(datasources func(ctx context.Context) ([]types.DatasourceInfo, error), filterType string) ReadHandler {
	return func(ctx context.Context, _ string) (string, error) {
		allInfos, err := datasources(ctx)
		if err != nil {
			return "", fmt.Errorf("listing your datasources: %w", err)
		}

		var filtered []types.DatasourceInfo
		if filterType == "" {
			if allInfos == nil {
				filtered = make([]types.DatasourceInfo, 0)
			} else {
				filtered = allInfos
			}
		} else {
			filtered = make([]types.DatasourceInfo, 0, len(allInfos))
			for _, info := range allInfos {
				if info.Type == filterType {
					filtered = append(filtered, info)
				}
			}
		}

		response := DatasourcesJSONResponse{Datasources: filtered}

		data, err := json.MarshalIndent(response, "", "  ")
		if err != nil {
			return "", fmt.Errorf("marshaling datasources: %w", err)
		}

		return string(data), nil
	}
}
