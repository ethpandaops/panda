package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/panda/internal/version"
	"github.com/ethpandaops/panda/pkg/auth/token"
	"github.com/ethpandaops/panda/pkg/types"
)

type Client interface {
	Service

	Discover(ctx context.Context) error

	EnsureAuthenticated(ctx context.Context) error
}

type ClientConfig struct {
	Name string

	URL string

	IssuerURL string

	ClientID string

	AuthMode string

	Username string

	Password string

	Resource string

	RefreshTokenTTL time.Duration

	DiscoveryInterval time.Duration

	HTTPTimeout time.Duration

	OnDiscover func()
}

func (c *ClientConfig) ApplyDefaults() {
	if c.Name == "" {
		c.Name = "primary"
	}

	if c.DiscoveryInterval == 0 {
		c.DiscoveryInterval = 60 * time.Second
	}

	if c.HTTPTimeout == 0 {
		c.HTTPTimeout = 30 * time.Second
	}
}

type proxyClient struct {
	log             logrus.FieldLogger
	cfg             ClientConfig
	httpClient      *http.Client
	queryHTTPClient *http.Client

	tokenSource token.Source

	mu          sync.RWMutex
	datasources *DatasourcesResponse
	stopCh      chan struct{}
	stopped     bool

	discovered atomic.Bool

	authPending atomic.Bool
}

const AuthModeClientCredentials = "client_credentials"

var ErrAuthenticationRequired = errors.New("proxy authentication required")

var (
	_ Client  = (*proxyClient)(nil)
	_ Service = (*proxyClient)(nil)
)

func NewClient(log logrus.FieldLogger, cfg ClientConfig) Client {
	cfg.ApplyDefaults()
	transport := &version.Transport{}

	c := &proxyClient{
		log: log.WithField("component", "proxy-client"),
		cfg: cfg,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   cfg.HTTPTimeout,
		},
		queryHTTPClient: &http.Client{Transport: transport},
		datasources:     &DatasourcesResponse{},
		stopCh:          make(chan struct{}),
	}

	issuerURL := strings.TrimRight(cfg.IssuerURL, "/")
	if issuerURL == "" {
		issuerURL = strings.TrimRight(cfg.URL, "/")
	}

	c.tokenSource = token.NewSource(log, token.Config{
		IssuerURL:       issuerURL,
		ClientID:        cfg.ClientID,
		Resource:        cfg.Resource,
		Username:        cfg.Username,
		Password:        cfg.Password,
		Mode:            cfg.AuthMode,
		RefreshTokenTTL: cfg.RefreshTokenTTL,
		MintTimeout:     cfg.HTTPTimeout,
	})

	return c
}

func (c *proxyClient) Start(ctx context.Context) error {
	c.log.WithField("url", c.cfg.URL).Info("Starting proxy client")

	if err := c.Discover(ctx); err != nil {
		if errors.Is(err, ErrAuthenticationRequired) {
			c.log.WithError(err).Warn("Proxy discovery skipped until authentication is configured")
		} else {
			c.log.WithError(err).Warn("Initial proxy discovery failed; continuing with background refresh")
		}
	}

	if c.cfg.DiscoveryInterval > 0 {
		go c.backgroundRefresh()
	}

	return nil
}

func (c *proxyClient) Stop(_ context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.stopped {
		return nil
	}

	c.stopped = true
	close(c.stopCh)

	c.log.Info("Proxy client stopped")

	return nil
}

func (c *proxyClient) URL() string {
	return c.cfg.URL
}

func (c *proxyClient) RegisterToken() string {
	if c.tokenSource == nil {
		return NoAuthToken
	}

	tok, err := c.tokenSource.Token(context.Background())
	if err != nil {
		c.log.WithError(err).Debug("Proxy access token is not available")

		return ""
	}

	return tok
}

func (c *proxyClient) Invalidate() {
	if c.tokenSource != nil {
		c.tokenSource.Invalidate()
	}
}

func (c *proxyClient) accessToken(ctx context.Context) (string, error) {
	if c.tokenSource == nil {
		return "", nil
	}

	tok, err := c.tokenSource.Token(ctx)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrAuthenticationRequired, err)
	}

	return tok, nil
}

func (c *proxyClient) RevokeToken() {
}

func namesToInfo(kind string, names []string, proxyName string) []types.DatasourceInfo {
	if len(names) == 0 {
		return nil
	}

	infos := make([]types.DatasourceInfo, 0, len(names))
	for _, name := range names {
		if name == "" {
			continue
		}
		infos = append(infos, types.DatasourceInfo{
			Type:      kind,
			Name:      name,
			ProxyName: proxyName,
		})
	}

	return infos
}

func normalizeInfo(kind string, infos []types.DatasourceInfo, proxyName string) []types.DatasourceInfo {
	if len(infos) == 0 {
		return nil
	}

	result := make([]types.DatasourceInfo, 0, len(infos))
	for _, info := range infos {
		if info.Name == "" {
			continue
		}
		if info.Type == "" {
			info.Type = kind
		}
		if info.ProxyName == "" {
			info.ProxyName = proxyName
		}
		result = append(result, info)
	}

	return result
}

func (c *proxyClient) EmbeddingAvailable() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.datasources.EmbeddingAvailable
}

func (c *proxyClient) EmbeddingModel() string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.datasources.EmbeddingModel
}

func (c *proxyClient) Discover(ctx context.Context) error {
	err := c.discoverOnce(ctx)
	if err != nil && errors.Is(err, ErrAuthenticationRequired) && c.tokenSource != nil {
		c.log.WithError(err).Debug("Proxy rejected token; invalidating and retrying")
		c.tokenSource.Invalidate()

		err = c.discoverOnce(ctx)
	}

	switch {
	case err == nil:
		c.discovered.Store(true)
		c.authPending.Store(false)
	case errors.Is(err, ErrAuthenticationRequired):
		c.authPending.Store(true)
	}

	return err
}

func (c *proxyClient) Ready() bool {
	return c.discovered.Load() || c.authPending.Load()
}

func (c *proxyClient) discoverOnce(ctx context.Context) error {
	url := fmt.Sprintf("%s/datasources", c.cfg.URL)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}

	tok, err := c.accessToken(ctx)
	if err != nil {
		return err
	}

	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetching datasources: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return fmt.Errorf("%w: %s", ErrAuthenticationRequired, strings.TrimSpace(string(body)))
		}

		return fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(body))
	}

	var datasources DatasourcesResponse
	if err := json.NewDecoder(resp.Body).Decode(&datasources); err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}

	c.mu.Lock()
	c.datasources = &datasources
	c.mu.Unlock()

	if c.cfg.OnDiscover != nil {
		c.cfg.OnDiscover()
	}

	c.log.WithField("embedding", datasources.EmbeddingAvailable).Debug("Discovered proxy")

	return nil
}

func (c *proxyClient) EnsureAuthenticated(ctx context.Context) error {
	if c.tokenSource == nil {
		return nil
	}

	if _, err := c.tokenSource.Token(ctx); err != nil {
		return fmt.Errorf(
			"not authenticated to proxy. Run `panda auth login` first: %w",
			err,
		)
	}

	return nil
}

func (c *proxyClient) backgroundRefresh() {
	ticker := time.NewTicker(c.cfg.DiscoveryInterval)
	defer ticker.Stop()

	for {
		select {
		case <-c.stopCh:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), c.cfg.HTTPTimeout)

			if err := c.Discover(ctx); err != nil {
				c.log.WithError(err).Warn("Background datasource refresh failed")
			}

			cancel()
		}
	}
}
