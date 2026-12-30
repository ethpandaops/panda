package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ethpandaops/panda/pkg/clusters"
	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/observability"
)

// Listeners configures one or both HTTP listeners.
type Listeners struct {
	Trusted *TrustedListener
	Public  *PublicListener
}

// TrustedListener grants operator access without credentials. Restrict access to the operator.
type TrustedListener struct {
	Host string
	Port int
	// BaseURL is the URL the operator reaches the listener on, when that is
	// not http://host:port. Requests may name its host.
	BaseURL string
	// AllowedHosts are further host names requests may name.
	AllowedHosts []string
}

// PublicListener answers callers its Identity authenticates.
type PublicListener struct {
	Host string
	Port int
	// URL is where callers reach the listener; upload links and previews
	// made through it point here.
	URL      string
	Identity Identity
	// Clusters runs kubectl and SSH commands for the connections whose person
	// allowed them. Without it, those operations don't exist.
	Clusters *clusters.Runner
}

// Identity authenticates the callers of a public listener and serves its own
// routes, such as sign-in.
type Identity interface {
	// AgentMiddleware admits requests that carry a connection's bearer token
	// and puts the connection on the context with grant.WithConnection.
	AgentMiddleware(next http.Handler) http.Handler
	// PersonMiddleware admits a signed-in person's browser session and puts
	// the person on the context with grant.WithPerson.
	PersonMiddleware(next http.Handler) http.Handler
	// Connection returns the person's connection grantID while it is active.
	Connection(ctx context.Context, principal, grantID string) (*grant.Connection, error)
	// Routes mounts the identity's own routes.
	Routes(r chi.Router)
}

func (l *TrustedListener) linkBase() string {
	if l.BaseURL != "" {
		return strings.TrimRight(l.BaseURL, "/")
	}

	host := l.Host
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}

	return "http://" + net.JoinHostPort(host, strconv.Itoa(l.Port))
}

type boundListener struct {
	name    string
	address string
	handler http.Handler
}

func (s *service) boundListeners() ([]boundListener, error) {
	var bound []boundListener

	if t := s.listeners.Trusted; t != nil {
		addr := net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
		bound = append(bound, boundListener{"trusted", addr, s.trustedHandler(refuseWebPages(t))})
	}

	if p := s.listeners.Public; p != nil {
		addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
		bound = append(bound, boundListener{"public", addr, s.publicHandler(p.Identity)})
	}

	if len(bound) == 0 {
		return nil, errors.New("the server has no listener to run")
	}

	return bound, nil
}

func (s *service) runHTTP(ctx context.Context) error {
	s.buildMCPTransports(s.listeners.Trusted)

	bound, err := s.boundListeners()
	if err != nil {
		return err
	}

	errCh := make(chan error, len(bound))

	for _, l := range bound {
		srv := &http.Server{
			Addr:              l.address,
			Handler:           l.handler,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
		}

		s.httpServers = append(s.httpServers, srv)
		s.log.WithField("address", l.address).WithField("listener", l.name).Info("Running HTTP listener (SSE + streamable-http)")

		go func() {
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- fmt.Errorf("%s listener on %s: %w", l.name, l.address, err)
			}
		}()
	}

	observability.ActiveConnections.Inc()
	defer observability.ActiveConnections.Dec()

	select {
	case <-ctx.Done():
	case <-s.done:
		return nil
	case err = <-errCh:
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	return errors.Join(err, s.shutdownHTTP(shutdownCtx))
}

func (s *service) shutdownHTTP(ctx context.Context) error {
	var errs []error

	for _, srv := range s.httpServers {
		if err := srv.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func (s *service) linkURL(ctx context.Context, path string) string {
	auth, ok := authorityFrom(ctx)

	switch {
	case !ok:
		return ""
	case auth.kind == principalOperator && s.listeners.Trusted != nil:
		return s.listeners.Trusted.linkBase() + path
	case auth.kind != principalOperator && s.listeners.Public != nil && s.listeners.Public.URL != "":
		return strings.TrimRight(s.listeners.Public.URL, "/") + path
	default:
		return ""
	}
}

func (s *service) uploadAuthority(ctx context.Context, owner, grantID string) (*authority, error) {
	if grantID == "" {
		if caller, ok := authorityFrom(ctx); ok && caller.kind == principalOperator {
			return caller, nil
		}

		return nil, errNoAuthority
	}

	if s.listeners.Public == nil {
		return nil, errNoAuthority
	}

	conn, err := s.listeners.Public.Identity.Connection(ctx, owner, grantID)
	if err != nil {
		return nil, err
	}

	return s.connectionAuthority(conn), nil
}

// DNS rebinding can send a browser to loopback with a foreign Host header.
func refuseWebPages(l *TrustedListener) func(http.Handler) http.Handler {
	names := map[string]bool{"localhost": true}

	if base, err := url.Parse(l.BaseURL); err == nil && base.Hostname() != "" {
		names[strings.ToLower(base.Hostname())] = true
	}

	for _, host := range l.AllowedHosts {
		names[strings.ToLower(host)] = true
	}

	return func(next http.Handler) http.Handler {
		sameOrigin := http.NewCrossOriginProtection().Handler(next)

		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host := r.Host
			if name, _, err := net.SplitHostPort(host); err == nil {
				host = name
			}

			host = strings.ToLower(strings.Trim(host, "[]"))

			if !names[host] && net.ParseIP(host) == nil {
				writeAPIError(w, http.StatusForbidden, fmt.Sprintf("this panda server answers only for localhost, IP addresses, "+
					"the host of server.base_url and server.allowed_hosts, not %q", host))

				return
			}

			sameOrigin.ServeHTTP(w, r)
		})
	}
}
