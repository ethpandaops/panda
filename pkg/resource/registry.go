package resource

import (
	"context"
	"fmt"
	"sync"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/pkg/types"
)

type ReadHandler = types.ReadHandler

type StaticResource = types.StaticResource

type TemplateResource = types.TemplateResource

type Registry interface {
	RegisterStatic(res StaticResource)

	RegisterTemplate(res TemplateResource)

	ListStatic() []mcp.Resource

	ListTemplates() []mcp.ResourceTemplate

	Read(ctx context.Context, uri string) (content string, mimeType string, err error)
}

type registry struct {
	log       logrus.FieldLogger
	mu        sync.RWMutex
	static    []StaticResource
	templates []TemplateResource
}

func NewRegistry(log logrus.FieldLogger) Registry {
	return &registry{
		log:       log.WithField("component", "resource_registry"),
		static:    make([]StaticResource, 0, 8),
		templates: make([]TemplateResource, 0, 4),
	}
}

func (r *registry) RegisterStatic(res StaticResource) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.static = append(r.static, res)
	r.log.WithField("uri", res.Resource.URI).Debug("Registered static resource")
}

func (r *registry) RegisterTemplate(res TemplateResource) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.templates = append(r.templates, res)

	templateURI := ""
	if res.Template.URITemplate != nil {
		templateURI = res.Template.URITemplate.Raw()
	}

	r.log.WithField("template", templateURI).Debug("Registered template resource")
}

func (r *registry) ListStatic() []mcp.Resource {
	r.mu.RLock()
	defer r.mu.RUnlock()

	resources := make([]mcp.Resource, len(r.static))
	for i, s := range r.static {
		resources[i] = s.Resource
	}

	return resources
}

func (r *registry) ListTemplates() []mcp.ResourceTemplate {
	r.mu.RLock()
	defer r.mu.RUnlock()

	templates := make([]mcp.ResourceTemplate, len(r.templates))
	for i, t := range r.templates {
		templates[i] = t.Template
	}

	return templates
}

func (r *registry) Read(ctx context.Context, uri string) (string, string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	r.log.WithField("uri", uri).Debug("Reading resource")

	for _, s := range r.static {
		if s.Resource.URI == uri {
			content, err := s.Handler(ctx, uri)
			if err != nil {
				return "", "", fmt.Errorf("reading static resource %s: %w", uri, err)
			}

			return content, s.Resource.MIMEType, nil
		}
	}

	for _, t := range r.templates {
		if t.Pattern.MatchString(uri) {
			content, err := t.Handler(ctx, uri)
			if err != nil {
				return "", "", fmt.Errorf("reading template resource %s: %w", uri, err)
			}

			return content, t.Template.MIMEType, nil
		}
	}

	return "", "", fmt.Errorf("unknown resource URI: %s", uri)
}

var _ Registry = (*registry)(nil)
