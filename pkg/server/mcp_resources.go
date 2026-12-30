package server

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/ethpandaops/panda/pkg/operations"
)

const skillScheme = "skill://"

func (s *service) addResources(srv *mcpserver.MCPServer) {
	if s.resourceRegistry == nil {
		return
	}

	for _, res := range s.resourceRegistry.ListStatic() {
		srv.AddResource(res, s.readResource)
	}

	for _, tmpl := range s.resourceRegistry.ListTemplates() {
		srv.AddResourceTemplate(tmpl, s.readResource)
	}
}

func (s *service) resourceHooks() *mcpserver.Hooks {
	hooks := &mcpserver.Hooks{}

	hooks.AddAfterListResources(func(ctx context.Context, _ any, _ *mcp.ListResourcesRequest, result *mcp.ListResourcesResult) {
		listed := s.listedResources(ctx)
		result.Resources = slices.DeleteFunc(result.Resources, func(r mcp.Resource) bool {
			return !strings.HasPrefix(r.URI, skillScheme) && !listed[r.URI]
		})
	})

	hooks.AddAfterListResourceTemplates(func(ctx context.Context, _ any, _ *mcp.ListResourceTemplatesRequest, result *mcp.ListResourceTemplatesResult) {
		listed := s.listedResources(ctx)
		result.ResourceTemplates = slices.DeleteFunc(result.ResourceTemplates, func(t mcp.ResourceTemplate) bool {
			return t.URITemplate == nil || !listed[t.URITemplate.Raw()]
		})
	})

	return hooks
}

func (s *service) listedResources(ctx context.Context) map[string]bool {
	caller, ok := authorityFrom(ctx)
	if !ok {
		return nil
	}

	media, err := s.callOperation(ctx, operations.ResourcesList.ID, nil, false)
	caller.recordCall(ctx, operations.ResourcesList.ID, resultStatus(media, err))

	if err != nil {
		return nil
	}

	data, err := io.ReadAll(media.Body)
	if err != nil {
		return nil
	}

	var list operations.Resources
	if err := json.Unmarshal(data, &list); err != nil {
		return nil
	}

	listed := make(map[string]bool, len(list.Resources)+len(list.Templates))

	for _, r := range list.Resources {
		listed[r.URI] = true
	}

	for _, t := range list.Templates {
		listed[t.URITemplate] = true
	}

	return listed
}

func (s *service) readResource(ctx context.Context, req mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
	caller, ok := authorityFrom(ctx)
	if !ok {
		return nil, errNoAuthority
	}

	uri := req.Params.URI

	args, err := json.Marshal(operations.ResourcesReadArgs{URI: uri})
	if err != nil {
		return nil, err
	}

	media, err := s.callOperation(ctx, operations.ResourcesRead.ID, args, false)
	if err == nil {
		media, err = boundedResult(media, caller.limits.ResponseBytes)
	}

	caller.recordCall(ctx, operations.ResourcesRead.ID, resultStatus(media, err))

	if err != nil {
		return nil, err
	}

	data, err := io.ReadAll(media.Body)
	if err != nil {
		return nil, err
	}

	return []mcp.ResourceContents{mcp.TextResourceContents{URI: uri, MIMEType: media.ContentType, Text: string(data)}}, nil
}
