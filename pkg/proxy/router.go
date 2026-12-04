package proxy

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/sirupsen/logrus"
)

// Router is a proxy client over several proxies. Which proxy owns a datasource
// depends on who asks, so the router does not track datasources.
type Router interface {
	Client

	// Primary returns the first external proxy client. It is nil when only
	// local clients are configured.
	Primary() Client

	// Routes returns every proxy client in configuration order, the embedded
	// local proxy last.
	Routes() []ClientRoute
}

// ClientRoute is one proxy client in a router.
type ClientRoute struct {
	// Name is the configured proxy identifier.
	Name string
	// Client is the underlying proxy client.
	Client Client
	// Local marks an in-process/local proxy. Local routes are never primary.
	Local bool
}

type routerClient struct {
	log     logrus.FieldLogger
	routes  []clientRoute
	primary *clientRoute
}

type clientRoute struct {
	name   string
	client Client
	local  bool
}

// NewRouter creates a multi-proxy router.
func NewRouter(log logrus.FieldLogger, routes []ClientRoute) Router {
	r := &routerClient{
		log:    log.WithField("component", "proxy-router"),
		routes: make([]clientRoute, 0, len(routes)),
	}

	for i, route := range routes {
		if route.Client == nil {
			continue
		}

		name := strings.TrimSpace(route.Name)
		if name == "" {
			name = defaultRouteName(i)
		}

		r.routes = append(r.routes, clientRoute{
			name:   name,
			client: route.Client,
			local:  route.Local,
		})
	}

	for i := range r.routes {
		if !r.routes[i].local {
			r.primary = &r.routes[i]

			break
		}
	}

	return r
}

func defaultRouteName(index int) string {
	if index == 0 {
		return "primary"
	}

	return fmt.Sprintf("proxy-%d", index+1)
}

// Start starts every wrapped proxy client.
func (r *routerClient) Start(ctx context.Context) error {
	if len(r.routes) == 0 {
		r.log.Warn("No proxy clients configured")

		return nil
	}

	var errs []error
	for _, route := range r.routes {
		if err := route.client.Start(ctx); err != nil {
			errs = append(errs, fmt.Errorf("starting proxy %q: %w", route.name, err))
		}
	}

	return errors.Join(errs...)
}

// Stop stops every wrapped proxy client.
func (r *routerClient) Stop(ctx context.Context) error {
	var errs []error
	for _, route := range r.routes {
		if err := route.client.Stop(ctx); err != nil {
			errs = append(errs, fmt.Errorf("stopping proxy %q: %w", route.name, err))
		}
	}

	return errors.Join(errs...)
}

// Discover refreshes datasource discovery on every wrapped proxy client.
func (r *routerClient) Discover(ctx context.Context) error {
	var errs []error
	for _, route := range r.routes {
		if err := route.client.Discover(ctx); err != nil {
			errs = append(errs, fmt.Errorf("discovering proxy %q: %w", route.name, err))
		}
	}

	return errors.Join(errs...)
}

// URL returns the primary proxy URL. It is empty when there is no external proxy.
func (r *routerClient) URL() string {
	primary := r.Primary()
	if primary == nil {
		return ""
	}

	return primary.URL()
}

// RegisterToken returns a primary-proxy token for primary-only proxy requests.
func (r *routerClient) RegisterToken() string {
	primary := r.Primary()
	if primary == nil {
		return ""
	}

	return primary.RegisterToken()
}

// Ready reports readiness across the wrapped clients. When an external
// (primary) proxy is configured, readiness tracks that proxy, since it owns the
// datasources users expect. With only local proxies, readiness requires every
// local client to have discovered at least once.
func (r *routerClient) Ready() bool {
	if r.primary != nil {
		return r.primary.client.Ready()
	}

	for i := range r.routes {
		if !r.routes[i].client.Ready() {
			return false
		}
	}

	return true
}

// Invalidate drops the primary proxy's cached token for primary-only requests.
func (r *routerClient) Invalidate() {
	primary := r.Primary()
	if primary == nil {
		return
	}

	primary.Invalidate()
}

// RevokeToken revokes a primary-proxy token for primary-only proxy requests.
func (r *routerClient) RevokeToken() {
	primary := r.Primary()
	if primary == nil {
		return
	}

	primary.RevokeToken()
}

// EnsureAuthenticated checks authentication for the primary external proxy.
func (r *routerClient) EnsureAuthenticated(ctx context.Context) error {
	primary := r.Primary()
	if primary == nil {
		return nil
	}

	return primary.EnsureAuthenticated(ctx)
}

// Routes returns every proxy client in configuration order.
func (r *routerClient) Routes() []ClientRoute {
	routes := make([]ClientRoute, 0, len(r.routes))
	for _, route := range r.routes {
		routes = append(routes, ClientRoute{Name: route.name, Client: route.client, Local: route.local})
	}

	return routes
}

// Primary returns the first external proxy client.
func (r *routerClient) Primary() Client {
	if r.primary == nil {
		return nil
	}

	return r.primary.client
}

// EmbeddingAvailable returns primary-proxy embedding availability.
func (r *routerClient) EmbeddingAvailable() bool {
	primary := r.Primary()
	if primary == nil {
		return false
	}

	return primary.EmbeddingAvailable()
}

// EmbeddingModel returns the primary-proxy legacy embedding model.
func (r *routerClient) EmbeddingModel() string {
	primary := r.Primary()
	if primary == nil {
		return ""
	}

	return primary.EmbeddingModel()
}

var (
	_ Client  = (*routerClient)(nil)
	_ Router  = (*routerClient)(nil)
	_ Service = (*routerClient)(nil)
)
