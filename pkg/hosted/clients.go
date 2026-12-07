package hosted

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"
)

const (
	clientMetadataTTL      = 24 * time.Hour
	clientMetadataMaxStale = 7 * 24 * time.Hour
	maxClientMetadataSize  = 64 << 10
	maxRegisteredURIs      = 10
	metadataFetchRate      = rate.Limit(5)
	metadataFetchBurst     = 20
)

var errMetadataInvalid = errors.New("invalid client metadata")

type clientResolver struct {
	store      *store
	http       *http.Client
	fetches    singleflight.Group
	fetchLimit *rate.Limiter
}

func newClientResolver(s *store) *clientResolver {
	return &clientResolver{store: s, http: publicOnlyHTTPClient(), fetchLimit: rate.NewLimiter(metadataFetchRate, metadataFetchBurst)}
}

func (r *clientResolver) ensureDeviceClient(ctx context.Context) error {
	return r.store.putClient(ctx, clientRecord{
		ID:         deviceClientID,
		Kind:       clientKindDevice,
		Name:       "Agent using device login",
		AuthMethod: string(oidc.AuthMethodNone),
	})
}

func (r *clientResolver) resolve(ctx context.Context, clientID string) (clientRecord, error) {
	rec, err := r.store.getClient(ctx, clientID)
	if err != nil && !errors.Is(err, errNotFound) {
		return clientRecord{}, err
	}

	cached := err == nil
	if cached && (rec.Kind != clientKindMetadata || time.Since(rec.FetchedAt) < clientMetadataTTL) {
		return rec, nil
	}

	if !strings.HasPrefix(clientID, "https://") {
		return clientRecord{}, oidc.ErrInvalidClient().WithDescription("unknown client")
	}

	v, fetchErr, _ := r.fetches.Do(clientID, func() (any, error) {
		fetched, err := r.fetchMetadata(context.WithoutCancel(ctx), clientID)
		if err != nil {
			return clientRecord{}, err
		}

		return fetched, r.store.putClient(context.WithoutCancel(ctx), fetched)
	})
	if fetchErr != nil {
		if cached && !errors.Is(fetchErr, errMetadataInvalid) && time.Since(rec.FetchedAt) < clientMetadataMaxStale {
			return rec, nil
		}

		return clientRecord{}, oidc.ErrInvalidClient().WithDescription("client metadata document: %s", fetchErr.Error())
	}

	return v.(clientRecord), nil
}

type clientMetadata struct {
	ClientID                string   `json:"client_id"`
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	JWKSURI                 string   `json:"jwks_uri"`
	GrantTypes              []string `json:"grant_types"`
}

func (r *clientResolver) fetchMetadata(ctx context.Context, clientID string) (clientRecord, error) {
	u, err := url.Parse(clientID)
	if err != nil || u.Scheme != "https" || u.Path == "" || u.Path == "/" || u.Fragment != "" || u.User != nil {
		return clientRecord{}, fmt.Errorf("%w: client_id must be an https URL with a path", errMetadataInvalid)
	}

	var doc clientMetadata
	if err := r.getJSON(ctx, clientID, &doc); err != nil {
		return clientRecord{}, err
	}

	return metadataRecord(clientID, doc)
}

func metadataRecord(clientID string, doc clientMetadata) (clientRecord, error) {
	clientURL, err := url.Parse(clientID)
	if err != nil {
		return clientRecord{}, fmt.Errorf("%w: client_id does not parse", errMetadataInvalid)
	}

	if doc.ClientID != clientID {
		return clientRecord{}, fmt.Errorf("%w: client_id in the document does not match its URL", errMetadataInvalid)
	}

	uris, err := validRedirectURIs(doc.RedirectURIs)
	if err != nil {
		return clientRecord{}, fmt.Errorf("%w: %s", errMetadataInvalid, err.Error())
	}

	rec := clientRecord{
		ID:           clientID,
		Kind:         clientKindMetadata,
		Name:         firstNonEmpty(agentName(doc.ClientName), clientURL.Host),
		Host:         clientURL.Hostname(),
		RedirectURIs: uris,
		AuthMethod:   string(oidc.AuthMethodNone),
	}

	if doc.TokenEndpointAuthMethod == string(oidc.AuthMethodPrivateKeyJWT) {
		if !strings.HasPrefix(doc.JWKSURI, "https://") {
			return clientRecord{}, fmt.Errorf("%w: private_key_jwt needs an https jwks_uri", errMetadataInvalid)
		}

		rec.AuthMethod = string(oidc.AuthMethodPrivateKeyJWT)
		rec.JWKSURI = doc.JWKSURI
	}

	return rec, nil
}

var loopbackHosts = []string{"127.0.0.1", "::1", "localhost"}

func validRedirectURI(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("redirect URI %q does not parse", raw)
	}

	switch {
	case u.Scheme == "" || u.Host == "" || u.Opaque != "":
		return nil, fmt.Errorf("redirect URI %q must be absolute", raw)
	case u.User != nil:
		return nil, fmt.Errorf("redirect URI %q must not contain userinfo", raw)
	case strings.Contains(raw, "#"):
		return nil, fmt.Errorf("redirect URI %q must not contain a fragment", raw)
	case u.Scheme == "https":
		return u, nil
	case u.Scheme == "http" && slices.Contains(loopbackHosts, u.Hostname()):
		return u, nil
	default:
		return nil, fmt.Errorf("redirect URI %q must be https, or http on 127.0.0.1, [::1] or localhost", raw)
	}
}

func validRedirectURIs(uris []string) ([]string, error) {
	if len(uris) == 0 || len(uris) > maxRegisteredURIs {
		return nil, fmt.Errorf("redirect_uris must contain 1 to %d URIs", maxRegisteredURIs)
	}

	out := make([]string, 0, len(uris))

	for _, uri := range uris {
		if _, err := validRedirectURI(uri); err != nil {
			return nil, err
		}

		if !slices.Contains(out, uri) {
			out = append(out, uri)
		}
	}

	return out, nil
}

func registeredRedirectURIs(uris []string) []string {
	out := []string{}

	for _, uri := range uris {
		if _, err := validRedirectURI(uri); err == nil {
			out = append(out, uri)
		}
	}

	return out
}

func redirectAllowed(registered []string, uri string) bool {
	requested, err := validRedirectURI(uri)
	if err != nil {
		return false
	}

	for _, r := range registered {
		reg, err := validRedirectURI(r)
		if err != nil {
			continue
		}

		if r == uri {
			return true
		}

		if requested.Scheme == "http" && reg.Scheme == "http" && requested.Hostname() == reg.Hostname() &&
			requested.EscapedPath() == reg.EscapedPath() && requested.RawQuery == reg.RawQuery {
			return true
		}
	}

	return false
}

func (r *clientResolver) clientKey(ctx context.Context, jwksURI, keyID string) (*jose.JSONWebKey, error) {
	var set jose.JSONWebKeySet
	if err := r.getJSON(ctx, jwksURI, &set); err != nil {
		return nil, err
	}

	keys := set.Key(keyID)
	if len(keys) == 0 {
		return nil, fmt.Errorf("key %q not found", keyID)
	}

	return &keys[0], nil
}

func (r *clientResolver) getJSON(ctx context.Context, target string, v any) error {
	if !strings.HasPrefix(target, "https://") {
		return fmt.Errorf("%w: only https URLs are fetched", errMetadataInvalid)
	}

	if r.fetchLimit != nil && !r.fetchLimit.Allow() {
		return errors.New("too many client metadata fetches; try again shortly")
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("%w: %s", errMetadataInvalid, err.Error())
	}

	req.Header.Set("Accept", "application/json")

	resp, err := r.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests:
		return fmt.Errorf("%w: fetching %s: status %d", errMetadataInvalid, target, resp.StatusCode)
	default:
		return fmt.Errorf("fetching %s: status %d", target, resp.StatusCode)
	}

	if err := json.NewDecoder(io.LimitReader(resp.Body, maxClientMetadataSize)).Decode(v); err != nil {
		return fmt.Errorf("%w: %s", errMetadataInvalid, err.Error())
	}

	return nil
}

type registrationRequest struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

func (r *clientResolver) register(ctx context.Context, req registrationRequest) (map[string]any, error) {
	uris, err := validRedirectURIs(req.RedirectURIs)
	if err != nil {
		return nil, err
	}

	name := agentName(req.ClientName)

	rec := clientRecord{
		ID:           "dcr_" + randomToken(12),
		Kind:         clientKindRegistered,
		Name:         firstNonEmpty(name, "Unnamed agent"),
		RedirectURIs: uris,
		AuthMethod:   string(oidc.AuthMethodNone),
	}

	resp := map[string]any{
		"client_id":                  rec.ID,
		"client_id_issued_at":        time.Now().Unix(),
		"client_name":                rec.Name,
		"redirect_uris":              uris,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	}

	if req.TokenEndpointAuthMethod == string(oidc.AuthMethodBasic) || req.TokenEndpointAuthMethod == string(oidc.AuthMethodPost) {
		secret := randomToken(32)
		rec.AuthMethod = req.TokenEndpointAuthMethod
		rec.SecretHash = hashToken(secret)
		resp["client_secret"] = secret
		resp["client_secret_expires_at"] = 0
		resp["token_endpoint_auth_method"] = req.TokenEndpointAuthMethod
	}

	return resp, r.store.putClient(ctx, rec)
}

func constantTimeEqual(a, b []byte) bool {
	return subtle.ConstantTimeCompare(a, b) == 1
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}

	return ""
}

var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
}

func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}

	for _, p := range nonPublicPrefixes {
		if p.Contains(ip) {
			return false
		}
	}

	return true
}

func publicOnlyHTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout: 3 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}

			ip, err := netip.ParseAddr(host)
			if err != nil || !publicAddress(ip) {
				return fmt.Errorf("refusing to connect to non-public address %s", host)
			}

			return nil
		},
	}

	return &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{Proxy: nil, DialContext: dialer.DialContext, ForceAttemptHTTP2: true},
	}
}

const maxAgentName = 64

func agentName(name string) string {
	name = strings.TrimSpace(name)
	for len(name) > maxAgentName {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}

	return name
}
