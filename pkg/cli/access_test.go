package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	for _, tc := range []struct {
		name     string
		args     []string
		statuses []string
		approve  string
		wantErr  string
	}{
		{name: "prints the link and the ID", args: []string{"k8s:exec", "eu/shop/pods/web-0", "--for", "30m", "--future-sessions"}},
		{name: "waits until it's approved", args: []string{"k8s:exec", "x/y", "--wait"}, statuses: []string{"pending", "pending", "approved"}},
		{name: "fails when it's deleted", args: []string{"k8s:exec", "x/y", "--wait"}, statuses: []string{"pending", "gone"}, wantErr: "g-1 was deleted or expired before anyone approved it"},
		{name: "fails when nobody answers in time", args: []string{"k8s:exec", "x/y", "--wait", "--timeout", "50ms"}, statuses: []string{"pending"}, wantErr: "g-1 wasn't approved within 50ms"},
		{name: "says why it was refused", args: []string{"forbidden", "x/y"}, wantErr: "answered 403: refused: no such action[2J"},
		{name: "refuses a link to another site", args: []string{"k8s:exec", "x/y"}, approve: "https://elsewhere.example.com/approve/g-1", wantErr: "without an approval link of its own"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateKubeState(t)
			t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

			issuer := newFakeKubeIssuer(t, 3600)
			service := newFakeApprovals(t, tc.statuses...)
			service.approve = tc.approve
			writePandaConfig(t, servedAccessServer(t, []access.Entry{approvalsEntryFor(issuer, service.URL)}).URL,
				"access:\n  - issuer_url: "+issuer.URL+"\n    client_id: agents\n")

			stdout, _, err := runAccessCommand(t, append([]string{"request"}, tc.args...)...)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, service.URL+"/approve/g-1\ng-1\n", stdout, "stdout holds only the link and the ID")
			require.Len(t, issuer.exchanged(), 1, "waiting reuses the token")
			assert.Equal(t, "approvals", issuer.exchanged()[0].Get("audience"))
			assert.Equal(t, "POST /requests Bearer cluster-token-1", service.called()[0])

			if len(tc.statuses) == 0 {
				assert.JSONEq(t, `{"action":"k8s:exec","resource":"eu/shop/pods/web-0","expires_in":1800,"future_sessions":true}`, service.bodies[0])
			}
		})
	}
}

func TestAccessPinsTheServiceAndRefusesServedChanges(t *testing.T) {
	isolateKubeState(t)
	t.Setenv(subjectTokenCommandEnv, "echo agent-jwt")

	issuer, otherIssuer := newFakeKubeIssuer(t, 3600), newFakeKubeIssuer(t, 3600)
	service, other := newFakeApprovals(t), newFakeApprovals(t)
	server := newChangingAccessServer(t)
	localConfig := "access:\n  - issuer_url: " + issuer.URL + "\n    client_id: agents\n  - issuer_url: " + otherIssuer.URL + "\n    client_id: agents\n"
	writePandaConfig(t, server.URL, localConfig)

	server.serve(approvalsEntryFor(issuer, service.URL))

	_, stderr, err := runAccessCommand(t, "delete", "g-1")
	require.NoError(t, err, stderr)

	pinned := readPinsFile(t)
	assert.Contains(t, string(pinned), `"url": "`+service.URL+`"`)

	otherAudience := approvalsEntryFor(issuer, service.URL)
	otherAudience.Approvals.Audience = "kubernetes-eu"

	for want, entry := range map[string]access.Entry{
		"approvals: URL was " + service.URL + ", now " + other.URL:                                                           approvalsEntryFor(issuer, other.URL),
		"approvals: audience was approvals, now kubernetes-eu":                                                               otherAudience,
		"approvals: issuer was " + issuer.URL + " (client agents), now " + otherIssuer.URL + " (client agents)":              approvalsEntryFor(otherIssuer, service.URL),
		"approvals: issuer was " + issuer.URL + " (client agents), now " + otherIssuer.URL + " (client agents)\n  approvals": approvalsEntryFor(otherIssuer, other.URL),
	} {
		server.serve(entry)

		calls, exchanges := len(service.called()), len(issuer.exchanged())
		_, _, err := runAccessCommand(t, "delete", "g-1")
		require.Error(t, err, want)
		assert.Contains(t, err.Error(), want)
		assert.Contains(t, err.Error(), "run 'panda access list --accept-changes'")
		assert.Len(t, service.called(), calls, "nothing is sent")
		assert.Empty(t, other.called(), "nothing is sent")
		assert.Len(t, issuer.exchanged(), exchanges, "no token is made")
		assert.Empty(t, otherIssuer.exchanged(), "no token is made")
		assert.Equal(t, pinned, readPinsFile(t))
	}

	server.serve(approvalsEntryFor(issuer, other.URL))

	_, stderr, err = runAccessCommand(t, "delete", "g-1", "--accept-changes")
	require.NoError(t, err, stderr)
	assert.Len(t, other.called(), 1)
	assert.NotContains(t, string(readPinsFile(t)), service.URL, "accepting a change replaces the pin")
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
	require.ErrorContains(t, err, "no access entry has an approvals service")

	local(entry(issuer, service.URL), entry(otherIssuer, other.URL))
	_, _, err = runAccessCommand(t, "delete", "g-1")
	require.ErrorContains(t, err, "pick one with --url")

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
