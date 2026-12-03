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
	"strings"
	"syscall"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/zitadel/oidc/v3/pkg/oidc"
)

const (
	clientMetadataTTL     = 24 * time.Hour
	maxClientMetadataSize = 64 << 10
	maxRegisteredURIs     = 10
)

type clientResolver struct {
	store *store
	http  *http.Client
}

func newClientResolver(s *store) *clientResolver {
	return &clientResolver{store: s, http: publicOnlyHTTPClient()}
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
	if err == nil && (rec.Kind != clientKindMetadata || time.Since(rec.FetchedAt) < clientMetadataTTL) {
		return rec, nil
	}

	if !strings.HasPrefix(clientID, "https://") {
		return clientRecord{}, oidc.ErrInvalidClient().WithDescription("unknown client")
	}

	fetched, fetchErr := r.fetchMetadata(ctx, clientID)
	if fetchErr != nil {
		if err == nil {
			return rec, nil
		}

		return clientRecord{}, oidc.ErrInvalidClient().WithDescription("client metadata document: %s", fetchErr.Error())
	}

	return fetched, r.store.putClient(ctx, fetched)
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
		return clientRecord{}, errors.New("client_id must be an https URL with a path")
	}

	var doc clientMetadata
	if err := r.getJSON(ctx, clientID, &doc); err != nil {
		return clientRecord{}, err
	}

	if doc.ClientID != clientID {
		return clientRecord{}, errors.New("client_id in the document does not match its URL")
	}

	if len(doc.RedirectURIs) == 0 {
		return clientRecord{}, errors.New("redirect_uris is required")
	}

	rec := clientRecord{
		ID:           clientID,
		Kind:         clientKindMetadata,
		Name:         firstNonEmpty(doc.ClientName, u.Host),
		Host:         u.Hostname(),
		RedirectURIs: doc.RedirectURIs,
		AuthMethod:   string(oidc.AuthMethodNone),
	}

	if doc.TokenEndpointAuthMethod == string(oidc.AuthMethodPrivateKeyJWT) {
		if doc.JWKSURI == "" {
			return clientRecord{}, errors.New("private_key_jwt needs jwks_uri")
		}

		rec.AuthMethod = string(oidc.AuthMethodPrivateKeyJWT)
		rec.JWKSURI = doc.JWKSURI
	}

	return rec, nil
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
		return errors.New("only https URLs are fetched")
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}

	req.Header.Set("Accept", "application/json")

	resp, err := r.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetching %s: status %d", target, resp.StatusCode)
	}

	return json.NewDecoder(io.LimitReader(resp.Body, maxClientMetadataSize)).Decode(v)
}

type registrationRequest struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

func (r *clientResolver) register(ctx context.Context, req registrationRequest) (map[string]any, error) {
	var uris []string

	for _, uri := range req.RedirectURIs {
		if strings.HasPrefix(uri, "https://") || strings.HasPrefix(uri, "http://127.0.0.1") ||
			strings.HasPrefix(uri, "http://localhost") || strings.HasPrefix(uri, "http://[::1]") {
			uris = append(uris, uri)
		}
	}

	if len(uris) == 0 || len(uris) > maxRegisteredURIs {
		return nil, errors.New("redirect_uris must contain 1 to 10 https or loopback URIs")
	}

	rec := clientRecord{
		ID:           "dcr_" + randomToken(12),
		Kind:         clientKindRegistered,
		Name:         firstNonEmpty(strings.TrimSpace(req.ClientName), "Unnamed agent"),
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
