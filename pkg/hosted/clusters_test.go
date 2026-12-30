package hosted

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/clusters"
	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/hosted/hostedtest"
)

func TestTheSweepRevokesClusterSignInsOfPeopleWhoLeft(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t, func(cfg *Config) {
		cfg.UpstreamRefreshInterval = time.Nanosecond
		cfg.Clusters = &clusters.Config{
			Entry: access.Entry{
				IssuerURL: cfg.Upstream.IssuerURL, ClientID: hostedtest.ClusterClient,
				Kubernetes: []access.Cluster{{Name: "blue", Server: "https://blue.example.com", Audience: "kubernetes-blue"}},
			},
			ClientSecret: hostedtest.ClusterSecret, EncryptionKey: hostedtest.EncryptionKey(), Groups: []string{"operators"},
		}
	})
	issuer := env.idp

	for _, person := range []string{"alice", "bob"} {
		issuer.AddUser(person, "operators")

		session := env.login(person)
		id := env.assertion(env.deviceTokens(session, Permissions{Features: []string{grant.FeatureClusters}}).AccessToken).Grant

		start := env.do(testRequest{method: http.MethodGet, target: clusterSignInPath + "?connection=" + id, cookies: []*http.Cookie{session}})
		require.Equal(t, http.StatusFound, start.Code, start.Body.String())

		to, err := url.Parse(start.Header().Get("Location"))
		require.NoError(t, err)

		query := url.Values{"code": {issuer.NewCode(person, to.Query().Get("nonce"))}, "state": {to.Query().Get("state")}}
		done := env.do(testRequest{
			method: http.MethodGet, target: clusterCallbackPath + "?" + query.Encode(), cookies: append(start.Result().Cookies(), session),
		})
		require.Equal(t, clusterResultPath("ready"), done.Header().Get("Location"), done.Body.String())
	}

	env.svc.recheckClusterHolders(t.Context())
	require.Equal(t, 2, issuer.ClusterSignIns())

	issuer.SetGroups("alice")
	env.svc.recheckClusterHolders(t.Context())
	assert.Equal(t, 1, issuer.ClusterSignIns(), "alice left and nothing of hers called panda since")
}
