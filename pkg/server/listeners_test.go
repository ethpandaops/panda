package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/proxy"
)

func withTestConnection(conn *grant.Connection) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(grant.WithConnection(r.Context(), conn)))
		})
	}
}

func withTestPerson(principal string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(grant.WithPerson(r.Context(), principal)))
		})
	}
}

func bothListeners(t *testing.T, svc *service, identity testIdentity) (trusted, public http.Handler) {
	t.Helper()

	svc.listeners = Listeners{
		Trusted: &TrustedListener{Host: "127.0.0.1", Port: 2481},
		Public:  &PublicListener{Host: "0.0.0.0", Port: 2480, URL: "https://panda.public.test", Identity: identity},
	}
	svc.buildLocalMCP()
	svc.buildMCPTransports(svc.listeners.Trusted)

	bound, err := svc.boundListeners()
	require.NoError(t, err)
	require.Len(t, bound, 2)
	assert.Equal(t, "127.0.0.1:2481", bound[0].address)
	assert.Equal(t, "0.0.0.0:2480", bound[1].address)

	return bound[0].handler, bound[1].handler
}

func send(h http.Handler, method, target, body string, header map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Host = "127.0.0.1:2481"
	r.Header.Set("Content-Type", "application/json")

	for name, value := range header {
		r.Header.Set(name, value)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)

	return rec
}

func TestOneServerRunsATrustedAndAPublicListenerSideBySide(t *testing.T) {
	t.Parallel()

	svc := parityService(t, &parityUpstream{}, true)
	conn := &grant.Connection{Principal: "alice", GrantID: "grt_alice", Permissions: grant.Permissions{Features: []string{proxy.FeatureUploads}}, ProxyHeaders: testProxyHeaders}
	trusted, public := bothListeners(t, svc, testIdentity{
		agent:  refuseWithoutHeader("X-Test-Agent", withTestConnection(conn)),
		person: refuseWithoutHeader("X-Test-Person", withTestPerson("alice")),
	})

	link := func(h http.Handler, header map[string]string) string {
		t.Helper()

		rec := send(h, http.MethodPost, "/api/v2/operations/uploads.create", `{"args":{"name":"report.txt"}}`, header)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var created operations.Upload
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))

		return created.UploadURL
	}

	assert.True(t, strings.HasPrefix(link(trusted, nil), "http://127.0.0.1:2481/upload/"), "the operator's upload link points at the trusted listener")
	assert.True(t, strings.HasPrefix(link(public, map[string]string{"X-Test-Agent": "yes"}), "https://panda.public.test/upload/"),
		"a connection's upload link points at the public listener")

	assert.Equal(t, refusedByTest, send(public, http.MethodPost, "/api/v2/operations/network.list", `{}`, nil).Code,
		"the public listener ran an operation without a connection")
	assert.Equal(t, http.StatusNotFound, send(public, http.MethodGet, "/api/v1/auth/status", "", map[string]string{"X-Test-Agent": "yes", "X-Test-Person": "yes"}).Code,
		"the public listener answered an operator route")
	assert.Equal(t, http.StatusNotFound, send(trusted, http.MethodGet, "/api/v1/search?q=x", "", nil).Code,
		"the trusted listener answered a connection route")

	crossSite := send(trusted, http.MethodPost, "/api/v2/operations/network.list", `{}`,
		map[string]string{"Origin": "https://attacker.example", "Sec-Fetch-Site": "cross-site"})
	assert.Equal(t, http.StatusForbidden, crossSite.Code, "the trusted listener ran a cross-site POST: %s", crossSite.Body.String())

	rebound := httptest.NewRequest(http.MethodPost, "/api/v2/operations/network.list", strings.NewReader(`{}`))
	rebound.Host = "attacker.example:2481"
	rebound.Header.Set("Content-Type", "application/json")

	foreign := httptest.NewRecorder()
	trusted.ServeHTTP(foreign, rebound)
	assert.Equal(t, http.StatusForbidden, foreign.Code, "the trusted listener answered a foreign Host: %s", foreign.Body.String())

	assert.Equal(t, http.StatusOK, send(trusted, http.MethodPost, "/api/v2/operations/network.list", `{}`, nil).Code,
		"the trusted listener refused its operator")
}

func TestUploadLinksRedeemOnlyAsTheAuthorityThatMadeThem(t *testing.T) {
	t.Parallel()

	svc := parityService(t, &parityUpstream{}, true)
	conn := &grant.Connection{Principal: "alice", GrantID: "grt_alice", Permissions: grant.Permissions{Features: []string{proxy.FeatureUploads}}, ProxyHeaders: testProxyHeaders}
	trusted, public := bothListeners(t, svc, testIdentity{
		agent:  refuseWithoutHeader("X-Test-Agent", withTestConnection(conn)),
		person: refuseWithoutHeader("X-Test-Person", withTestPerson("alice")),
		connection: func(_ context.Context, principal, grantID string) (*grant.Connection, error) {
			if principal == conn.Principal && grantID == conn.GrantID {
				return conn, nil
			}

			return nil, errNoAuthority
		},
	})

	link := func(h http.Handler, header map[string]string) string {
		t.Helper()

		rec := send(h, http.MethodPost, "/api/v2/operations/uploads.create", `{"args":{"name":"report.txt"}}`, header)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var created operations.Upload
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))

		u, err := url.Parse(created.UploadURL)
		require.NoError(t, err)

		return u.Path
	}

	put := func(h http.Handler, host, target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPut, target, strings.NewReader("bytes"))
		r.Host = host

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)

		return rec
	}

	connection := map[string]string{"X-Test-Agent": "yes"}
	before := len(svc.uploads.items)

	rec := put(public, "panda.public.test", link(trusted, nil))
	assert.Equal(t, http.StatusForbidden, rec.Code, "the public listener redeemed the operator's upload link: %s", rec.Body.String())
	assert.Len(t, svc.uploads.items, before, "the public listener stored an upload as the operator")

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"the operator's link on the trusted listener": put(trusted, "127.0.0.1:2481", link(trusted, nil)),
		"a connection's link on the public listener":  put(public, "panda.public.test", link(public, connection)),
		"a connection's link on the trusted listener": put(trusted, "127.0.0.1:2481", link(public, connection)),
	} {
		assert.Equal(t, http.StatusOK, rec.Code, "%s: %s", name, rec.Body.String())
	}
}

func TestUploadsKeepTheAuthorityThatMadeThem(t *testing.T) {
	t.Parallel()

	svc := parityService(t, &parityUpstream{}, true)
	_, public := bothListeners(t, svc, testIdentity{
		agent:  passThrough,
		person: withTestPerson("alice"),
	})

	operatorUpload, err := svc.uploadsCreate(withAuthority(context.Background(), svc.operatorAuthority()), operations.UploadsCreateArgs{Name: "mine.txt", Content: "operator"})
	require.NoError(t, err)

	rec := send(public, http.MethodPost, "/api/v1/uploads/publish", `{"id":"`+operatorUpload.ID+`"}`, map[string]string{"X-Panda-CSRF": "1"})
	assert.Equal(t, http.StatusNotFound, rec.Code, "a person published the operator's upload: %s", rec.Body.String())

	noOne := testUploadService()
	id := noOne.uploads.put("anonymous.txt", "text/plain", []byte("x"))

	raw := httptest.NewRecorder()
	noOne.handleUploadServeRaw(raw, httptest.NewRequest(http.MethodGet, "/u/"+id+"/raw", nil))
	assert.Equal(t, http.StatusNotFound, raw.Code, "an upload was served to a request without authority")

	_, err = svc.uploadAuthority(context.Background(), "alice", "grt_gone")
	assert.Error(t, err, "an upload rebound to a connection the identity no longer knows")

	_, err = svc.uploadAuthority(context.Background(), "", "")
	assert.ErrorIs(t, err, errNoAuthority, "an operator's upload rebound to the operator for a request without authority")

	operator, err := svc.uploadAuthority(operatorContext(), "", "")
	require.NoError(t, err)
	assert.Equal(t, principalOperator, operator.kind)

	_, err = testUploadService().uploadAuthority(operatorContext(), "alice", "grt_alice")
	assert.ErrorIs(t, err, errNoAuthority, "a connection's upload rebound on a server with no identity")
}
