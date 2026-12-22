package server

import (
	"bytes"
	"context"
	"net/http"
	"strings"

	"github.com/ethpandaops/panda/pkg/operations"
)

const resourcesUnavailable = "resource registry is unavailable"

func (s *service) resourceBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.ResourcesList, s.resourcesList),
		operations.Bind(operations.ResourcesRead, s.resourcesRead),
	}
}

func (s *service) resourcesList(ctx context.Context, _ struct{}) (operations.Resources, error) {
	if s.resourceRegistry == nil {
		return operations.Resources{}, operations.NewError(http.StatusServiceUnavailable, resourcesUnavailable)
	}

	caller, _ := authorityFrom(ctx)
	static := s.resourceRegistry.ListStatic()
	list := operations.Resources{Resources: make([]operations.Resource, 0, len(static))}

	for _, res := range static {
		if !caller.mayListResource(res.URI) {
			continue
		}

		list.Resources = append(list.Resources, operations.Resource{
			URI:         res.URI,
			Name:        res.Name,
			Description: res.Description,
			MIMEType:    res.MIMEType,
		})
	}

	templates := s.resourceRegistry.ListTemplates()
	list.Templates = make([]operations.ResourceTemplate, 0, len(templates))

	for _, tmpl := range templates {
		uriTemplate := ""
		if tmpl.URITemplate != nil {
			uriTemplate = tmpl.URITemplate.Raw()
		}

		if !caller.mayListResource(uriTemplate) {
			continue
		}

		list.Templates = append(list.Templates, operations.ResourceTemplate{
			URITemplate: uriTemplate,
			Name:        tmpl.Name,
			Description: tmpl.Description,
			MIMEType:    tmpl.MIMEType,
		})
	}

	return list, nil
}

func (s *service) resourcesRead(ctx context.Context, args operations.ResourcesReadArgs) (operations.Media, error) {
	uri := strings.TrimSpace(args.URI)

	if f, ok := agentSkillFile(uri); ok {
		return operations.Media{ContentType: f.mimeType, Body: bytes.NewReader(f.content)}, nil
	}

	if s.resourceRegistry == nil {
		return operations.Media{}, operations.NewError(http.StatusServiceUnavailable, resourcesUnavailable)
	}

	content, mimeType, err := s.resourceRegistry.Read(ctx, uri)
	if err != nil {
		message := err.Error()

		if candidates := s.resolveResources(uri, defaultResolveLimit); len(candidates) > 0 {
			message += "; did you mean:"
			for _, c := range candidates {
				message += "\n  " + strings.TrimSpace(c.URI+"  "+c.Title)
			}
		}

		return operations.Media{}, operations.NewError(http.StatusBadRequest, message)
	}

	if mimeType == "" {
		mimeType = "text/plain; charset=utf-8"
	}

	return operations.Media{ContentType: mimeType, Body: strings.NewReader(content)}, nil
}
