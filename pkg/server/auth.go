package server

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/sirupsen/logrus"

	authclient "github.com/ethpandaops/panda/pkg/auth/client"
	authstore "github.com/ethpandaops/panda/pkg/auth/store"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

const minLoginPollWindow = 5 * time.Minute

const loginDiscoveryTimeout = time.Minute

type credentialTarget struct {
	issuerURL string
	clientID  string
	resource  string
	enabled   bool
}

type credentialController struct {
	log    logrus.FieldLogger
	target credentialTarget

	newClient func(credentialTarget) authclient.Client
	newStore  func(credentialTarget, authclient.Client) authstore.Store

	discover func(context.Context) error

	mu      sync.Mutex
	pending *pendingLogin
}

type pendingLogin struct {
	state  serverapi.AuthLoginState
	err    string
	cancel context.CancelFunc
}

func newCredentialController(log logrus.FieldLogger, meta *serverapi.ProxyAuthMetadataResponse) *credentialController {
	if meta == nil || !meta.Enabled {
		return nil
	}

	target := credentialTarget{
		issuerURL: meta.IssuerURL,
		clientID:  meta.ClientID,
		resource:  meta.Resource,
		enabled:   meta.Enabled,
	}

	return &credentialController{
		log:    log.WithField("component", "credential-controller"),
		target: target,
		newClient: func(t credentialTarget) authclient.Client {
			return authclient.New(log, authclient.Config{
				IssuerURL: t.issuerURL,
				ClientID:  t.clientID,
				Resource:  t.resource,
			})
		},
		newStore: func(t credentialTarget, c authclient.Client) authstore.Store {
			return authstore.New(log, authstore.Config{
				AuthClient: c,
				IssuerURL:  t.issuerURL,
				ClientID:   t.clientID,
				Resource:   t.resource,
			})
		},
	}
}

func (c *credentialController) Status() serverapi.AuthStatusResponse {
	resp := serverapi.AuthStatusResponse{
		Enabled:   c.target.enabled,
		IssuerURL: c.target.issuerURL,
		ClientID:  c.target.clientID,
		Resource:  c.target.resource,
	}

	store := c.newStore(c.target, nil)
	resp.CredentialsPath = store.Path()

	tokens, err := store.Load()
	if err != nil || tokens == nil {
		return resp
	}

	hasValidAccess := tokens.ExpiresAt.After(time.Now())
	resp.Authenticated = hasValidAccess || tokens.RefreshToken != ""
	resp.Expired = !hasValidAccess
	resp.RefreshTokenPresent = tokens.RefreshToken != ""

	expiresAt := tokens.ExpiresAt
	resp.ExpiresAt = &expiresAt

	if !tokens.RefreshTokenIssuedAt.IsZero() {
		issuedAt := tokens.RefreshTokenIssuedAt
		resp.RefreshTokenIssuedAt = &issuedAt
	}

	return resp
}

func (c *credentialController) BeginLogin(ctx context.Context) (serverapi.AuthLoginResponse, error) {
	client := c.newClient(c.target)

	device, err := client.BeginDeviceLogin(ctx)
	if err != nil {
		return serverapi.AuthLoginResponse{}, fmt.Errorf("starting device login: %w", err)
	}

	window := minLoginPollWindow
	if device.ExpiresIn > 0 {
		window = time.Duration(device.ExpiresIn) * time.Second
	}

	pollCtx, cancel := context.WithTimeout(context.Background(), window)

	p := &pendingLogin{state: serverapi.AuthLoginPending, cancel: cancel}

	c.mu.Lock()
	if c.pending != nil && c.pending.cancel != nil {
		c.pending.cancel()
	}
	c.pending = p
	c.mu.Unlock()

	go c.runLogin(pollCtx, client, device, p)

	return serverapi.AuthLoginResponse{
		Enabled:                 true,
		VerificationURI:         device.VerificationURI,
		VerificationURIComplete: device.VerificationURIComplete,
		UserCode:                device.UserCode,
		ExpiresIn:               device.ExpiresIn,
		Interval:                device.Interval,
	}, nil
}

func (c *credentialController) LoginState() serverapi.AuthLoginStateResponse {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.pending == nil {
		return serverapi.AuthLoginStateResponse{State: serverapi.AuthLoginNone}
	}

	return serverapi.AuthLoginStateResponse{State: c.pending.state, Error: c.pending.err}
}

func (c *credentialController) Logout() error {
	c.mu.Lock()
	if c.pending != nil && c.pending.cancel != nil {
		c.pending.cancel()
	}
	c.pending = nil
	c.mu.Unlock()

	return c.newStore(c.target, nil).Clear()
}

func (c *credentialController) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.pending != nil && c.pending.cancel != nil {
		c.pending.cancel()
	}

	c.pending = nil
}

func (c *credentialController) runLogin(
	ctx context.Context,
	client authclient.Client,
	device *authclient.DeviceAuth,
	p *pendingLogin,
) {
	defer p.cancel()

	tokens, err := client.PollDeviceLogin(ctx, device)
	if !c.saveLogin(client, tokens, err, p) {
		return
	}

	if c.discover != nil {
		discoverCtx, cancel := context.WithTimeout(context.Background(), loginDiscoveryTimeout)
		if err := c.discover(discoverCtx); err != nil {
			c.log.WithError(err).Warn("Datasource discovery after login failed; background refresh will retry")
		}

		cancel()
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.pending == p {
		p.state = serverapi.AuthLoginAuthenticated
	}
}

func (c *credentialController) saveLogin(
	client authclient.Client,
	tokens *authclient.Tokens,
	pollErr error,
	p *pendingLogin,
) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.pending != p {
		return false
	}

	if pollErr != nil {
		p.state = serverapi.AuthLoginError
		p.err = pollErr.Error()

		return false
	}

	if saveErr := c.newStore(c.target, client).Save(tokens); saveErr != nil {
		p.state = serverapi.AuthLoginError
		p.err = saveErr.Error()

		return false
	}

	return true
}

func (s *service) handleAuthStatus(w http.ResponseWriter, _ *http.Request) {
	if s.credentials == nil {
		writeJSON(w, http.StatusOK, serverapi.AuthStatusResponse{})

		return
	}

	writeJSON(w, http.StatusOK, s.credentials.Status())
}

func (s *service) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if s.credentials == nil {
		writeJSON(w, http.StatusOK, serverapi.AuthLoginResponse{Enabled: false})

		return
	}

	resp, err := s.credentials.BeginLogin(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())

		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *service) handleAuthLoginState(w http.ResponseWriter, _ *http.Request) {
	if s.credentials == nil {
		writeJSON(w, http.StatusOK, serverapi.AuthLoginStateResponse{State: serverapi.AuthLoginNone})

		return
	}

	writeJSON(w, http.StatusOK, s.credentials.LoginState())
}

func (s *service) handleAuthLogout(w http.ResponseWriter, _ *http.Request) {
	if s.credentials == nil {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})

		return
	}

	if err := s.credentials.Logout(); err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("clearing credentials: %v", err))

		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
