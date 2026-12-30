package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/clusters"
	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/hosted"
	"github.com/ethpandaops/panda/pkg/hosted/hostedtest"
	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/sshaccess/sshtest"
)

const clusterGroup = "operators"

var clusterPermission = grant.Permissions{Features: []string{grant.FeatureClusters}}

var getPods = map[string]any{"cluster": "blue", "command": []string{"get", "pods", "-n", "web"}}

type clusterListener struct {
	*hostedListener
	network *sshtest.Network
	ca      *sshtest.CA
	logs    *logtest.Hook
	ran     string
}

func newClusterListener(t *testing.T) *clusterListener {
	t.Helper()

	dir := t.TempDir()
	ran := filepath.Join(dir, "ran")
	script := `#!/bin/sh
if [ "$1" = version ]; then echo '{"clientVersion":{"gitVersion":"v1.36.0"}}'; exit 0; fi
{ echo "$@"; /bin/cat "$KUBECONFIG"; echo; env; } >> '` + ran + `'
echo "ran $*"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "kubectl"), []byte(script), 0o755))
	t.Setenv("PATH", dir)
	t.Setenv("PANDA_TEST_SECRET", "the server's own secret")

	ca := sshtest.NewCA(t)
	network := sshtest.NewNetwork(t, ca.Key, "web-1.lab")

	var cfg clusters.Config

	l := newHostedListener(t, func(c *hosted.Config, idp *hostedtest.IdP) {
		sshSettings := network.Entry(idp.URL(), ca.URL).SSH
		cfg = clusters.Config{
			Entry: access.Entry{
				IssuerURL: idp.URL(), ClientID: hostedtest.ClusterClient,
				Kubernetes: []access.Cluster{
					{Name: "blue", Server: "https://blue.example.com", Audience: "kubernetes-blue"},
					{Name: "green", Server: "https://green.example.com", Audience: "kubernetes-green"},
				},
				SSH: sshSettings,
			},
			ClientSecret:  hostedtest.ClusterSecret,
			EncryptionKey: hostedtest.EncryptionKey(),
			Groups:        []string{clusterGroup},
		}
		c.Clusters = &cfg
		c.UpstreamRefreshInterval = time.Nanosecond
	})

	log, logs := logtest.NewNullLogger()
	l.svc.clusters = clusters.New(log, cfg, dir)

	return &clusterListener{hostedListener: l, network: network, ca: ca, logs: logs, ran: ran}
}

func (l *clusterListener) member(sub string) *http.Cookie {
	l.t.Helper()

	l.idp.AddUser(sub, clusterGroup)

	return hostedtest.Login(l.t, l.handler, l.idp, sub)
}

func (l *clusterListener) signInPath(token string) string {
	l.t.Helper()

	rec := l.operation(token, "kubectl.read", getPods)
	require.Equal(l.t, http.StatusPreconditionRequired, rec.Code, rec.Body.String())

	_, after, found := strings.Cut(rec.Body.String(), "http://localhost:2480")
	require.True(l.t, found, rec.Body.String())

	link, err := url.Parse(strings.Fields(after)[0])
	require.NoError(l.t, err)
	require.Equal(l.t, "/auth/login", link.Path, "the link works for someone who has to sign in to panda first")

	return link.Query().Get("return_to")
}

type startedSignIn struct {
	cookies []*http.Cookie
	query   url.Values
}

func (l *clusterListener) startSignIn(path string, session *http.Cookie) startedSignIn {
	l.t.Helper()

	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.AddCookie(session)
	rec := l.serve(r)
	require.Equal(l.t, http.StatusFound, rec.Code, rec.Body.String())

	location, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(l.t, err)
	require.Equal(l.t, hostedtest.ClusterClient, location.Query().Get("client_id"))

	return startedSignIn{cookies: rec.Result().Cookies(), query: location.Query()}
}

func (l *clusterListener) finishSignIn(started startedSignIn, session *http.Cookie, approver string) *httptest.ResponseRecorder {
	l.t.Helper()

	query := url.Values{"code": {l.idp.NewCode(approver, started.query.Get("nonce"))}, "state": {started.query.Get("state")}}
	r := httptest.NewRequest(http.MethodGet, "/auth/clusters/callback?"+query.Encode(), nil)
	r.AddCookie(session)

	for _, cookie := range started.cookies {
		r.AddCookie(cookie)
	}

	return l.serve(r)
}

func (l *clusterListener) signIn(token string, session *http.Cookie, sub string) {
	l.t.Helper()

	rec := l.finishSignIn(l.startSignIn(l.signInPath(token), session), session, sub)
	require.Equal(l.t, "/connections?clusters=ready", rec.Header().Get("Location"), rec.Body.String())
}

func (l *clusterListener) setPermissions(session *http.Cookie, permissions grant.Permissions) {
	l.t.Helper()

	rec := hostedtest.Web(l.t, l.handler, http.MethodPatch, "/api/hosted/v1/connections/"+l.connectionID(session), session, map[string]any{"permissions": permissions})
	require.Equal(l.t, http.StatusOK, rec.Code, rec.Body.String())
}

func output(t *testing.T, rec *httptest.ResponseRecorder) operations.CommandOutput {
	t.Helper()

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var out operations.CommandOutput
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))

	return out
}

func TestClusterCommandsRunAsTheConnectionsAgent(t *testing.T) {
	l := newClusterListener(t)
	alice := l.member("alice")
	token := l.connect(alice, clusterPermission)
	l.signIn(token, alice, "alice")
	l.logs.Reset()

	read := l.operation(token, "kubectl.read", getPods)
	deleted := l.operation(token, "kubectl.run", map[string]any{"cluster": "green", "command": []string{"delete", "pod", "web-1"}})
	shell := l.operation(token, "ssh.run", map[string]any{"cluster": "lab", "host": "web-1", "command": "uptime"})

	assert.Equal(t, "ran get --namespace=web -- pods\n", output(t, read).Stdout)
	assert.Equal(t, "root ran uptime\n", output(t, shell).Stdout)
	assert.Equal(t, []string{"root: uptime"}, l.network.Commands())

	exchanges := l.idp.Exchanges()
	require.Len(t, exchanges, 3, "every command gets its own token")
	assert.Equal(t, []string{"kubernetes-blue", "kubernetes-green", "ssh-ca"}, []string{exchanges[0].Audience, exchanges[1].Audience, exchanges[2].Audience})

	ran, err := os.ReadFile(l.ran)
	require.NoError(t, err)
	blue, green, _ := strings.Cut(string(ran), "delete ")
	assert.Contains(t, blue, `"server":"https://blue.example.com"`)
	assert.Contains(t, blue, exchanges[0].Token)
	assert.Contains(t, green, `"server":"https://green.example.com"`)
	assert.Contains(t, green, exchanges[1].Token)
	assert.NotContains(t, string(ran), "the server's own secret")

	signed := l.ca.Signed()
	require.Len(t, signed, 1)
	assert.Equal(t, exchanges[2].Token, signed[0].OTT)
	assert.Equal(t, []string{"root@web-1.lab"}, signed[0].Principals)
	assert.Equal(t, "5m", signed[0].ValidBefore)

	var logged []string

	for _, entry := range l.logs.AllEntries() {
		line, err := (&logrus.JSONFormatter{}).Format(entry)
		require.NoError(t, err)
		logged = append(logged, string(line))

		assert.Equal(t, "alice", entry.Data["person"])
		assert.Equal(t, l.connectionID(alice), entry.Data["connection"])
		assert.Contains(t, entry.Data["ran_as"], "agent:alice/")
	}

	require.Len(t, logged, 6, "each command is logged before and after it runs")
	assert.Contains(t, logged[4], `"command":"[\"uptime\"]"`)
	assert.Contains(t, logged[4], `"target":"root@web-1.lab"`)

	answers := read.Body.String() + deleted.Body.String() + shell.Body.String()
	for _, exchange := range exchanges {
		assert.NotContains(t, answers+strings.Join(logged, ""), exchange.Token)
	}
}

func TestAClusterSignInBelongsToOneConnectionOfOnePerson(t *testing.T) {
	l := newClusterListener(t)
	alice, bob := l.member("alice"), l.member("bob")
	first, second, bobs := l.connect(alice, clusterPermission), l.connect(alice, clusterPermission), l.connect(bob, clusterPermission)

	alicesLink := l.signInPath(first)

	r := httptest.NewRequest(http.MethodGet, alicesLink, nil)
	r.AddCookie(bob)
	assert.Equal(t, http.StatusNotFound, l.serve(r).Code, "bob can't approve for alice's connection")

	started := l.startSignIn(alicesLink, alice)
	assert.Equal(t, http.StatusBadRequest, l.finishSignIn(started, bob, "bob").Code, "bob can't finish what alice started")
	assert.Equal(t, http.StatusBadRequest, l.finishSignIn(startedSignIn{query: started.query}, alice, "alice").Code, "a browser that started nothing can't finish")

	other := l.finishSignIn(l.startSignIn(alicesLink, alice), alice, "bob")
	assert.Equal(t, "/connections?clusters=failed", other.Header().Get("Location"), "alice's connection can't hold bob's sign-in")
	l.signInPath(first)

	l.signIn(first, alice, "alice")
	output(t, l.operation(first, "kubectl.read", getPods))

	l.signInPath(second)
	l.signInPath(bobs)

	l.signIn(bobs, bob, "bob")
	assert.Contains(t, output(t, l.operation(bobs, "kubectl.read", getPods)).RanAs, "agent:bob/")
	assert.Contains(t, output(t, l.operation(first, "kubectl.read", getPods)).RanAs, "agent:alice/")
	l.signInPath(second)
}

func TestClusterCommandsDontExistForAnyoneElse(t *testing.T) {
	l := newClusterListener(t)
	alice, carol := l.member("alice"), l.person("carol")
	asked := grant.Permissions{AllData: true, Features: []string{grant.FeatureClusters}}

	member, unticked, outsider := l.connect(alice, asked), l.connect(alice, allDataPermission), l.connect(carol, asked)
	l.signIn(member, alice, "alice")

	offered := func(token, query string) string {
		r := httptest.NewRequest(http.MethodGet, "/api/v2/search?q="+url.QueryEscape(query), nil)
		r.Header.Set("Authorization", "Bearer "+token)
		rec := l.serve(r)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		return rec.Body.String()
	}

	accessOf := func(session *http.Cookie) string {
		return hostedtest.Web(t, l.handler, http.MethodGet, "/api/hosted/v1/access", session, nil).Body.String()
	}

	assertHidden := func(token string) {
		t.Helper()

		for _, query := range []string{"", "kubectl.read", "kubectl.run ssh.run"} {
			assert.NotContains(t, offered(token, query), "kubectl")
			assert.NotContains(t, offered(token, query), "ssh.run")
		}

		for _, id := range []string{"kubectl.read", "kubectl.run", "ssh.run"} {
			for _, args := range []map[string]any{getPods, {}} {
				got, unknown := l.operation(token, id, args), l.operation(token, "no.such", args)
				assert.Equal(t, unknown.Code, got.Code)
				assert.Equal(t, strings.ReplaceAll(unknown.Body.String(), "no.such", id), got.Body.String())
			}

			misplaced := httptest.NewRequest(http.MethodPost, "/api/v2/operations/"+id, strings.NewReader(`{"cluster":"blue"}`))
			misplaced.Header.Set("Authorization", "Bearer "+token)
			assert.Equal(t, http.StatusNotFound, l.serve(misplaced).Code)
		}
	}

	assert.Contains(t, offered(member, "kubectl.read"), `"blue"`)
	assert.Contains(t, offered(member, "ssh.run"), `"lab"`)
	assert.Contains(t, accessOf(alice), `"clusters"`)
	assert.NotContains(t, accessOf(carol), `"clusters"`)

	assertHidden(unticked)
	assertHidden(outsider)

	l.idp.SetGroups("alice")
	assertHidden(member)
	assert.NotContains(t, accessOf(alice), `"clusters"`)
	assert.Empty(t, l.idp.Exchanges(), "nothing hidden got a token")
}

var allDataPermission = grant.Permissions{AllData: true}

func TestEndingAConnectionsAccessRevokesItsClusterSignIn(t *testing.T) {
	l := newClusterListener(t)
	alice := l.member("alice")
	id := func() string { return l.connectionID(alice) }

	for name, end := range map[string]func(){
		"untick": func() {
			rec := hostedtest.Web(t, l.handler, http.MethodPatch, "/api/hosted/v1/connections/"+id(), alice, map[string]any{"permissions": allDataPermission})
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			hostedtest.Web(t, l.handler, http.MethodDelete, "/api/hosted/v1/connections/"+id(), alice, nil)
		},
		"revoke": func() {
			hostedtest.Web(t, l.handler, http.MethodDelete, "/api/hosted/v1/connections/"+id(), alice, nil)
		},
		"revoke all": func() { hostedtest.Web(t, l.handler, http.MethodDelete, "/api/hosted/v1/connections", alice, nil) },
	} {
		token := l.connect(alice, clusterPermission)
		l.signIn(token, alice, "alice")
		require.Equal(t, 1, l.idp.ClusterSignIns(), name)

		end()

		assert.NotEqual(t, http.StatusOK, l.operation(token, "kubectl.read", getPods).Code, name)
		assert.Zero(t, l.idp.ClusterSignIns(), name)
	}
}

func TestClusterCommandsReportRefusalsAndMistakes(t *testing.T) {
	l := newClusterListener(t)
	alice := l.member("alice")
	token := l.connect(alice, clusterPermission)
	l.signIn(token, alice, "alice")

	kubectl := func(words ...string) map[string]any { return map[string]any{"cluster": "blue", "command": words} }

	for _, tc := range []struct {
		id     string
		args   map[string]any
		status int
	}{
		{"kubectl.read", kubectl("exec", "web-1", "--", "id"), http.StatusBadRequest},
		{"kubectl.run", kubectl("get", "pods"), http.StatusBadRequest},
		{"kubectl.read", kubectl("get", "pods", "--server=https://evil.example"), http.StatusBadRequest},
		{"kubectl.read", map[string]any{"cluster": "red", "command": []string{"get", "pods"}}, http.StatusBadRequest},
		{"ssh.run", map[string]any{"cluster": "evil.example", "host": "web-1", "command": "id"}, http.StatusBadRequest},
		{"ssh.run", map[string]any{"cluster": "lab", "host": "admin@web-1", "command": "id"}, http.StatusBadRequest},
		{"ssh.run", map[string]any{"cluster": "lab", "host": "web-1", "command": " "}, http.StatusBadRequest},
		{"ssh.run", map[string]any{"cluster": "lab", "host": "web-1", "command": strings.Repeat("x", 9<<10)}, http.StatusBadRequest},
	} {
		rec := l.operation(token, tc.id, tc.args)
		assert.Equal(t, tc.status, rec.Code, "%s %v: %s", tc.id, tc.args, rec.Body.String())
	}

	assert.Empty(t, l.idp.Exchanges(), "a mistake got a token")

	refused := l.logs.AllEntries()
	require.Len(t, refused, 9, "one line for asking to sign in, and one for each mistake")

	for _, entry := range refused[1:] {
		assert.Equal(t, "Cluster command refused", entry.Message)
		assert.Equal(t, "alice", entry.Data["person"])
		assert.NotEmpty(t, entry.Data["target"])
		assert.NotEmpty(t, entry.Data["command"])
		assert.Less(t, len(entry.Data["command"].(string)), 9<<10)
	}

	assert.Equal(t, 3, output(t, l.operation(token, "ssh.run", map[string]any{"cluster": "lab", "host": "web-1", "command": "exit 3"})).ExitCode)

	l.ca.Set(time.Minute, http.StatusForbidden, "")
	assert.Equal(t, http.StatusForbidden, l.operation(token, "ssh.run", map[string]any{"cluster": "lab", "host": "web-1", "command": "id"}).Code)

	l.ca.Set(time.Minute, 0, "")
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(l.ran), "ssh_known_hosts"),
		[]byte("web-1.lab "+string(ssh.MarshalAuthorizedKey(sshtest.NewSigner(t).PublicKey()))), 0o600))
	unreachable := l.operation(token, "ssh.run", map[string]any{"cluster": "lab", "host": "web-1", "command": "id"})
	assert.Equal(t, http.StatusBadGateway, unreachable.Code)
	assert.NotContains(t, unreachable.Body.String(), "host key", "the reason is only in the log")
	assert.ErrorContains(t, l.logs.LastEntry().Data["error"].(error), "host key")
	assert.Equal(t, []string{"root: exit 3"}, l.network.Commands())
}

func TestAClusterSignInLastsUntilTheIssuerEndsIt(t *testing.T) {
	l := newClusterListener(t)
	alice := l.member("alice")
	first, second := l.connect(alice, clusterPermission), l.connect(alice, clusterPermission)
	l.signIn(first, alice, "alice")

	name := output(t, l.operation(first, "kubectl.read", getPods)).RanAs

	l.idp.EndClusterAccessTokens()

	var wg sync.WaitGroup

	for range 3 {
		wg.Go(func() {
			rec := l.operation(first, "kubectl.read", getPods)
			assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), name, "a refreshed sign-in keeps its agent's name")
		})
	}

	wg.Wait()

	var stored []byte
	require.NoError(t, l.db.QueryRow(t.Context(), "SELECT sealed FROM hosted_cluster_sign_ins").Scan(&stored))
	assert.NotContains(t, string(stored), "cluster-", "the stored sign-in is encrypted")

	_, err := l.db.Exec(t.Context(), `INSERT INTO hosted_cluster_sign_ins (grant_id, sealed)
		SELECT g.id, s.sealed FROM hosted_grants g, hosted_cluster_sign_ins s WHERE g.id <> s.grant_id`)
	require.NoError(t, err)
	l.signInPath(second)
	assert.Len(t, l.idp.Exchanges(), 4, "a sign-in copied to another connection doesn't work there")

	l.idp.EndClusterSignIns()
	l.signInPath(first)
}

func TestAClusterSignInTheIssuerCouldNotRevokeIsRevokedLater(t *testing.T) {
	l := newClusterListener(t)
	alice := l.member("alice")
	token := l.connect(alice, clusterPermission)
	l.signIn(token, alice, "alice")

	revokeAll := func() {
		require.Equal(t, http.StatusNoContent, hostedtest.Web(t, l.handler, http.MethodDelete, "/api/hosted/v1/connections", alice, nil).Code)
	}

	l.idp.Configure(func(f *hostedtest.IdP) { f.RefuseRevocations = true })
	l.setPermissions(alice, allDataPermission)
	l.setPermissions(alice, clusterPermission)
	l.signInPath(token)
	revokeAll()
	require.Equal(t, http.StatusUnauthorized, l.operation(token, "kubectl.read", getPods).Code)
	require.Equal(t, 1, l.idp.ClusterSignIns())

	l.idp.Configure(func(f *hostedtest.IdP) { f.RefuseRevocations = false })
	revokeAll()
	assert.Zero(t, l.idp.ClusterSignIns())
}

func TestLeavingAndRejoiningTakesANewApproval(t *testing.T) {
	l := newClusterListener(t)
	alice := l.member("alice")
	token := l.connect(alice, clusterPermission)
	l.signIn(token, alice, "alice")
	output(t, l.operation(token, "kubectl.read", getPods))

	l.idp.Configure(func(f *hostedtest.IdP) { f.RefuseRevocations = true })
	l.idp.SetGroups("alice")
	require.Equal(t, http.StatusNotFound, l.operation(token, "kubectl.read", getPods).Code)

	l.idp.SetGroups("alice", clusterGroup)
	l.signInPath(token)
}

func TestClusterSignInPagesLookMissingToEveryoneElse(t *testing.T) {
	l := newClusterListener(t)
	alice, carol := l.member("alice"), l.person("carol")
	l.connect(alice, clusterPermission)

	page := "/auth/clusters?connection=" + l.connectionID(alice)

	ask := func(method, path string, session *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		if session != nil {
			r.AddCookie(session)
		}

		return l.serve(r)
	}

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		for _, session := range []*http.Cookie{nil, carol} {
			for _, path := range []string{page, "/auth/clusters/callback?code=x&state=y"} {
				got, want := ask(method, path, session), ask(method, "/auth/no-such-page", session)
				assert.Equal(t, want.Code, got.Code, "%s %s", method, path)
				assert.Equal(t, want.Body.String(), got.Body.String())
				assert.Equal(t, want.Header(), got.Header())
			}
		}
	}

	assert.Equal(t, http.StatusFound, ask(http.MethodGet, page, alice).Code)
}
