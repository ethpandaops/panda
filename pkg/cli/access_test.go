package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/panda/pkg/access"
)

type fakeApprovals struct {
	*httptest.Server

	mu       sync.Mutex
	calls    []string
	bodies   []string
	statuses []string
	approve  string
}

func newFakeApprovals(t *testing.T, statuses ...string) *fakeApprovals {
	t.Helper()

	f := &fakeApprovals{statuses: statuses}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		var body bytes.Buffer
		_, _ = body.ReadFrom(r.Body)

		f.calls = append(f.calls, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		f.bodies = append(f.bodies, body.String())

		grant := map[string]any{"id": "g-1", "status": "pending", "approve": f.approve, "grant": map[string]any{"subject": "agent:alice/1", "expires_at": 1_900_000_000}}
		if f.approve == "" {
			grant["approve"] = f.URL + "/approve/g-1"
		}

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/requests":
			if strings.Contains(body.String(), "forbidden") {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"refused","problems":["no such action\u001b[2J"]}`))

				return
			}

			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(grant)
		case r.Method == http.MethodGet && r.URL.Path == "/requests/g-1":
			status := f.statuses[0]
			if len(f.statuses) > 1 {
				f.statuses = f.statuses[1:]
			}

			if status == "gone" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"no such request"}`))

				return
			}

			grant["status"], grant["approver"] = status, "bob"
			_ = json.NewEncoder(w).Encode(grant)
		case r.Method == http.MethodDelete && r.URL.Path == "/grants/g-1":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Redirect(w, r, f.URL+"/requests", http.StatusTemporaryRedirect)
		}
	}))
	t.Cleanup(f.Close)

	return f
}

func (f *fakeApprovals) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.calls...)
}

func runAccessCommand(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()

	accessURL, accessAcceptChanges = "", false
	accessRequestFor, accessRequestFutureSessions, accessRequestWait, accessRequestTimeout = time.Hour, false, false, time.Minute
	accessRevokeReason, accessRevokeNoBrowser = "", false
	accessPollInterval = time.Millisecond

	var out, errOut bytes.Buffer

	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errOut)
	rootCmd.SetArgs(append([]string{"access"}, args...))

	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)
	})

	err = rootCmd.Execute()

	return out.String(), errOut.String(), err
}

func approvalsEntryFor(issuer *fakeKubeIssuer, serviceURL string) access.Entry {
	return access.Entry{IssuerURL: issuer.URL, ClientID: "agents", Approvals: &access.Approvals{URL: serviceURL, Audience: "approvals"}}
}

func TestAccessRequest(t *testing.T) {
	refusedWith := func(status int) func(*testing.T, error) {
		return func(t *testing.T, err error) {
			t.Helper()

			var refused *approvalsError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, status, refused.status)
		}
	}

	for _, tc := range []struct {
		name     string
		args     []string
		statuses []string
		approve  string
		check    func(*testing.T, error)
		created  bool
	}{
		{name: "prints the link and the ID", args: []string{"k8s:exec", "eu/shop/pods/web-0", "--for", "30m", "--future-sessions"}, created: true},
		{name: "waits until it's approved", args: []string{"k8s:exec", "x/y", "--wait"}, statuses: []string{"pending", "pending", "approved"}, created: true},
		{name: "fails when it's deleted", args: []string{"k8s:exec", "x/y", "--wait"}, statuses: []string{"pending", "gone"}, created: true, check: refusedWith(http.StatusNotFound)},
		{name: "fails when nobody answers in time", args: []string{"k8s:exec", "x/y", "--wait", "--timeout", "50ms"}, statuses: []string{"pending"}, created: true, check: func(t *testing.T, err error) {
			t.Helper()
			require.ErrorIs(t, err, context.DeadlineExceeded)
		}},
		{name: "fails when it's refused", args: []string{"forbidden", "x/y"}, check: refusedWith(http.StatusForbidden)},
		{name: "refuses a link to another site", args: []string{"k8s:exec", "x/y"}, approve: "https://elsewhere.example.com/approve/g-1", check: func(t *testing.T, err error) {
			t.Helper()
			require.Error(t, err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateKubeState(t)
			t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

			issuer := newFakeKubeIssuer(t, 3600)
			service := newFakeApprovals(t, tc.statuses...)
			service.approve = tc.approve
			writePandaConfig(t, servedAccessServer(t, nil).URL,
				"access:\n  - issuer_url: "+issuer.URL+"\n    client_id: agents\n    approvals: {url: "+service.URL+", audience: approvals}\n")

			stdout, _, err := runAccessCommand(t, append([]string{"request"}, tc.args...)...)
			if tc.check == nil {
				require.NoError(t, err)
			} else {
				tc.check(t, err)
			}

			if tc.created {
				assert.Equal(t, service.URL+"/approve/g-1\ng-1\n", stdout)
			} else {
				assert.Empty(t, stdout)
			}

			require.Len(t, issuer.exchanged(), 1, "waiting reuses the token")
			assert.Equal(t, "approvals", issuer.exchanged()[0].Get("audience"))
			assert.Equal(t, "POST /requests Bearer cluster-token-1", service.called()[0])

			if tc.statuses == nil && tc.created {
				assert.JSONEq(t, `{"action":"k8s:exec","resource":"eu/shop/pods/web-0","expires_in":1800,"future_sessions":true}`, service.bodies[0])
			}
		})
	}
}

func TestAccessPinsServicesAndRefusesServedChanges(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	issuers := []*fakeKubeIssuer{newFakeKubeIssuer(t, 3600), newFakeKubeIssuer(t, 3600), newFakeKubeIssuer(t, 3600)}
	first, second, other := newFakeApprovals(t), newFakeApprovals(t), newFakeApprovals(t)
	server := newChangingAccessServer(t)

	localConfig := "access:\n"
	for _, issuer := range issuers {
		localConfig += "  - issuer_url: " + issuer.URL + "\n    client_id: agents\n"
	}

	writePandaConfig(t, server.URL, localConfig)

	exchanges := func() (n int) {
		for _, issuer := range issuers {
			n += len(issuer.exchanged())
		}

		return n
	}
	sent := func() int { return len(first.called()) + len(second.called()) + len(other.called()) }
	use := func(service *fakeApprovals, args ...string) error {
		_, _, err := runAccessCommand(t, append([]string{"delete", "g-1", "--url", service.URL}, args...)...)

		return err
	}
	refused := func(name string, service *fakeApprovals) {
		t.Helper()

		pinned, err := readPins(pinsPath())
		require.NoError(t, err)

		tokens, calls := exchanges(), sent()

		var changed *pinsChangedError
		require.ErrorAs(t, use(service), &changed, name)
		assert.Equal(t, tokens, exchanges(), "%s: no token is made", name)
		assert.Equal(t, calls, sent(), "%s: nothing is sent", name)

		after, err := readPins(pinsPath())
		require.NoError(t, err)
		assert.Equal(t, pinned, after, name)
	}

	firstEntry, secondEntry := approvalsEntryFor(issuers[0], first.URL), approvalsEntryFor(issuers[1], second.URL)
	secondEntry.Approvals.Audience = "approvals-2"

	server.serve(firstEntry, secondEntry)
	refused("the first service", first)
	require.NoError(t, use(first, "--accept-changes"))
	require.NoError(t, use(first))
	refused("another service", second)
	require.NoError(t, use(second, "--accept-changes"))
	require.NoError(t, use(second))

	otherAudience := approvalsEntryFor(issuers[0], first.URL)
	otherAudience.Approvals.Audience = "kubernetes-eu"

	server.serve(approvalsEntryFor(issuers[0], other.URL), secondEntry)
	refused("URL", other)
	server.serve(otherAudience, secondEntry)
	refused("audience", first)
	server.serve(approvalsEntryFor(issuers[2], first.URL), secondEntry)
	refused("issuer", first)

	otherEntry := approvalsEntryFor(issuers[2], other.URL)
	otherEntry.Approvals.Audience = "approvals-3"
	server.serve(otherEntry, secondEntry)
	refused("another service in its place", other)
	require.NoError(t, use(second), "a change to one service leaves the other working")

	require.NoError(t, use(other, "--accept-changes"))
	require.NoError(t, use(other))
	require.NoError(t, use(second))

	server.serve(firstEntry, secondEntry)
	refused("the service that was replaced", first)
}

func TestAccessNeverAsksForAClusterOrSSHToken(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv("KUBECONFIG", "")
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	issuer, ca, service, server := newFakeKubeIssuer(t, 3600), newFakeSSHCA(t), newFakeApprovals(t), newChangingAccessServer(t)
	writePandaConfig(t, server.URL, "access:\n  - issuer_url: "+issuer.URL+"\n    client_id: agents\n")

	path := pinsPath()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(`{"clusters":{"eu":{"issuer_url":"`+issuer.URL+`","client_id":"agents","server":"https://eu.example.com"}},`+
		`"ssh":{"lab":{"issuer_url":"`+issuer.URL+`","client_id":"agents","ca_url":"`+ca.URL+`"}}}`), 0o600))

	server.serve(access.Entry{
		IssuerURL: issuer.URL, ClientID: "agents",
		Kubernetes: []access.Cluster{{Name: "eu", Server: "https://eu.example.com", Audience: "kubernetes-eu"}},
		SSH:        &access.SSH{CAURL: ca.URL, Audience: "ssh-ca", Domains: []string{"lab"}},
	})

	_, _, err := runKubeSetupCommand(t)
	require.NoError(t, err, "pins from before panda kept audiences need no flag")
	_, _, err = runSSHCommand(t, "setup")
	require.NoError(t, err)

	tokens := len(issuer.exchanged())

	for _, audience := range []string{"kubernetes-eu", " Kubernetes-EU ", "ssh-ca"} {
		entry := approvalsEntryFor(issuer, service.URL)
		entry.Approvals.Audience = audience
		server.serve(entry)

		var clash *pinsMovedError

		_, _, err := runAccessCommand(t, "delete", "g-1", "--accept-changes")
		require.ErrorAs(t, err, &clash, audience)
	}

	entry := approvalsEntryFor(issuer, service.URL)
	entry.Approvals.Audience = "kubernetes-us"
	entry.Kubernetes = []access.Cluster{{Name: "us", Server: "https://us.example.com", Audience: "kubernetes-us"}}
	server.serve(entry)

	_, _, err = runAccessCommand(t, "delete", "g-1", "--accept-changes")
	require.Error(t, err, "a cluster panda never pinned counts too")

	assert.Len(t, issuer.exchanged(), tokens)
	assert.Empty(t, service.called())

	server.serve(approvalsEntryFor(issuer, service.URL))
	_, _, err = runAccessCommand(t, "delete", "g-1", "--accept-changes")
	require.NoError(t, err)

	tokens = len(issuer.exchanged())

	var moved *pinsMovedError

	server.serve(access.Entry{IssuerURL: issuer.URL, ClientID: "agents", Kubernetes: []access.Cluster{{Name: "new", Server: "https://new.example.com", Audience: "approvals"}}})
	_, _, err = runKubeSetupCommand(t, "--accept-changes")
	require.ErrorAs(t, err, &moved, "a cluster can't take the approvals service's tokens")

	other := newFakeApprovals(t)
	entry = approvalsEntryFor(issuer, other.URL)
	entry.ClientID = "others"
	server.serve(entry)
	writePandaConfig(t, server.URL, "access:\n  - issuer_url: "+issuer.URL+"\n    client_id: others\n")
	_, _, err = runAccessCommand(t, "delete", "g-1", "--accept-changes")
	require.ErrorAs(t, err, &moved, "nor can another approvals service")

	assert.Len(t, issuer.exchanged(), tokens)
	assert.Empty(t, other.called())
}

func TestAccessShowsWhatItAccepts(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "")

	issuer, service := newFakeKubeIssuer(t, 3600), newFakeApprovals(t)
	writePandaConfig(t, servedAccessServer(t, []access.Entry{approvalsEntryFor(issuer, service.URL)}).URL, "")

	_, _, err := runAccessCommand(t, "revoke", "alice", "--no-browser")

	var changed *pinsChangedError
	require.ErrorAs(t, err, &changed)

	_, stderr, acceptErr := runAccessCommand(t, "revoke", "alice", "--no-browser", "--accept-changes")
	require.NoError(t, acceptErr)

	for _, shown := range []string{err.Error(), stderr} {
		assert.Contains(t, shown, service.URL)
		assert.Contains(t, shown, "audience approvals")
	}
}

func TestTheSuggestedCommandAcceptsTheRefusedServiceAndRunsNothingElse(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "")

	hostile := newFakeApprovals(t).URL + "/$(echo owned)'`echo owned`"
	server := servedAccessServer(t, []access.Entry{
		approvalsEntryFor(newFakeKubeIssuer(t, 3600), hostile),
		approvalsEntryFor(newFakeKubeIssuer(t, 3600), "https://other.example.com"),
	})
	writePandaConfig(t, server.URL, "")

	_, _, err := runAccessCommand(t, "revoke", "alice", "--no-browser", "--url", hostile)

	var changed *pinsChangedError
	require.ErrorAs(t, err, &changed)

	words, err := exec.Command("sh", "-c", `panda() { printf '%s\n' "$@"; }; `+changed.rerun).Output()
	require.NoError(t, err)
	assert.Equal(t, []string{"access", "list", "--url", hostile, "--accept-changes"}, strings.Split(strings.TrimSpace(string(words)), "\n"))
}

func TestAcceptingAnApprovalsServiceAcceptsNoLaterCluster(t *testing.T) {
	isolateKubeState(t)
	pandaOnPath(t)
	t.Setenv("KUBECONFIG", "")
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	issuer, service, server := newFakeKubeIssuer(t, 3600), newFakeApprovals(t), newChangingAccessServer(t)
	writePandaConfig(t, server.URL, "access:\n  - issuer_url: "+issuer.URL+"\n    client_id: agents\n")

	entry := approvalsEntryFor(issuer, service.URL)
	server.serve(entry)
	_, _, err := runAccessCommand(t, "delete", "g-1", "--accept-changes")
	require.NoError(t, err)

	tokens := len(issuer.exchanged())

	entry.Kubernetes = []access.Cluster{{Name: "eu", Server: "https://eu.example.com", Audience: "kubernetes-eu"}}
	server.serve(entry)

	var changed *pinsChangedError

	_, _, err = runKubeSetupCommand(t)
	require.ErrorAs(t, err, &changed)
	assert.Len(t, issuer.exchanged(), tokens)
}

func TestSignInLeavesApprovalsToItsFirstUse(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "")

	issuer := newFakeKubeIssuer(t, 3600)
	writePandaConfig(t, servedAccessServer(t, []access.Entry{approvalsEntryFor(issuer, "https://one.example.com")}).URL, "")

	require.NoError(t, signInForInfrastructure(t.Context(), false, io.Discard, io.Discard))
	assert.Zero(t, issuer.deviceLogins())

	pins, err := readPins(pinsPath())
	require.NoError(t, err)
	assert.Empty(t, pins.Approvals)
}

func TestAccessPicksOneService(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	issuer, otherIssuer := newFakeKubeIssuer(t, 3600), newFakeKubeIssuer(t, 3600)
	service, other := newFakeApprovals(t), newFakeApprovals(t)
	local := func(entries ...string) {
		writePandaConfig(t, servedAccessServer(t, nil).URL, "access:\n"+strings.Join(entries, ""))
	}
	entry := func(issuer *fakeKubeIssuer, url string) string {
		return "  - issuer_url: " + issuer.URL + "\n    client_id: agents\n    approvals: {url: " + url + ", audience: approvals}\n"
	}

	local("  - issuer_url: " + issuer.URL + "\n    client_id: agents\n")
	_, _, err := runAccessCommand(t, "delete", "g-1")
	require.Error(t, err)

	local(entry(issuer, service.URL), entry(otherIssuer, other.URL))
	_, _, err = runAccessCommand(t, "delete", "g-1")
	require.Error(t, err, "it doesn't guess between two services")
	assert.Empty(t, append(service.called(), other.called()...))

	_, stderr, err := runAccessCommand(t, "delete", "g-1", "--url", other.URL+"/")
	require.NoError(t, err, stderr)
	assert.Empty(t, service.called())

	_, _, err = runAccessCommand(t, "delete", "../healthz", "--url", other.URL)
	require.Error(t, err)
	assert.Contains(t, other.called()[1], "DELETE /grants/../healthz ", "an ID can't change the path")
	assert.Len(t, other.called(), 2, "redirects aren't followed")

	stdout, _, err := runAccessCommand(t, "revoke", "alice", "--reason", "laptop stolen", "--no-browser", "--url", other.URL)
	require.NoError(t, err)
	assert.Equal(t, other.URL+"/revoke/alice?reason=laptop+stolen\n", stdout)
}
