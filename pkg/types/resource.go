package types

import (
	"context"
	"regexp"

	"github.com/mark3labs/mcp-go/mcp"
)

type ReadHandler func(ctx context.Context, uri string) (string, error)

type StaticResource struct {
	Resource mcp.Resource
	Handler  ReadHandler
}

type TemplateResource struct {
	Template mcp.ResourceTemplate
	Pattern  *regexp.Regexp
	Handler  ReadHandler
}
