package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/sshaccess"
)

type fakeKubeIssuer struct {
	*httptest.Server

	mu        sync.Mutex
	exchanges []url.Values
	devices   int
	expiresIn int
	refuse    string
	verify    string
}

func newFakeKubeIssuer(t *testing.T, expiresIn int) *fakeKubeIssuer {
	t.Helper()

	f := &fakeKubeIssuer{expiresIn: expiresIn}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                        f.URL,
				"token_endpoint":                f.URL + "/token",
				"device_authorization_endpoint": f.URL + "/device",
			})
		case "/device":
			f.mu.Lock()
			f.devices++
			verify := f.verify
			f.mu.Unlock()

			if verify == "" {
				verify = f.URL + "/activate?code=123456"
			}

			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":               "device-code",
				"user_code":                 "123456",
				"verification_uri":          f.URL + "/activate",
				"verification_uri_complete": verify,
				"expires_in":                600,
				"interval":                  1,
			})
		case "/token":
			_ = r.ParseForm()

			switch r.PostForm.Get("grant_type") {
			case "urn:ietf:params:oauth:grant-type:device_code":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "device-access-token",
					"id_token":      "device-id-token",
					"refresh_token": "device-refresh-token",
					"token_type":    "Bearer",
					"expires_in":    3600,
				})
			case "urn:ietf:params:oauth:grant-type:token-exchange":
				if r.PostForm.Get("audience") == f.refuse {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"invalid_target"}`))

					return
				}

				f.mu.Lock()
				f.exchanges = append(f.exchanges, r.PostForm)
				n := len(f.exchanges)
				f.mu.Unlock()

				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "cluster-token-" + string(rune('0'+n)),
					"token_type":   "Bearer",
					"expires_in":   f.expiresIn,
				})
			default:
				t.Errorf("unexpected grant %q", r.PostForm.Get("grant_type"))
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)

	return f
}

func (f *fakeKubeIssuer) deviceLogins() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.devices
}

func (f *fakeKubeIssuer) exchanged() []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]url.Values(nil), f.exchanges...)
}

func runKubeTokenCommand(t *testing.T, args ...string) (stdout, stderr string) {
	t.Helper()

	kubeSubjectCommand, kubeCluster = "", ""

	fresh := &cobra.Command{}
	fresh.Flags().StringSliceVar(&kubeScopes, "scope", []string{"openid"}, "")
	kubeTokenCmd.Flags().Lookup("scope").Value = fresh.Flags().Lookup("scope").Value

	var out, errOut bytes.Buffer

	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errOut)
	rootCmd.SetArgs(append([]string{"kube", "token"}, args...))

	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)
	})

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("panda kube token: %v\nstderr: %s", err, errOut.String())
	}

	return out.String(), errOut.String()
}

func execCredentialToken(t *testing.T, stdout string) string {
	t.Helper()

	var cred struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		Status     struct {
			Token string `json:"token"`
		} `json:"status"`
	}

	if err := json.Unmarshal([]byte(stdout), &cred); err != nil {
		t.Fatalf("stdout is not an ExecCredential: %v\n%s", err, stdout)
	}

	if cred.APIVersion != "client.authentication.k8s.io/v1" || cred.Kind != "ExecCredential" {
		t.Fatalf("unexpected ExecCredential header: %s", stdout)
	}

	return cred.Status.Token
}

func TestKubeTokenHelpLeavesTheEnvironmentCommandOut(t *testing.T) {
	if os.Getenv("PANDA_TEST_KUBE_TOKEN_HELP") == "1" {
		rootCmd.SetArgs([]string{"kube", "token", "--help"})
		_ = rootCmd.Execute()

		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestKubeTokenHelpLeavesTheEnvironmentCommandOut$")
	cmd.Env = append(os.Environ(), "PANDA_TEST_KUBE_TOKEN_HELP=1", subjectTokenCommandEnv+"=print-a-secret-token")

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("running kube token --help: %v\n%s", err, out)
	}

	if !strings.Contains(string(out), "--subject-token-command") || strings.Contains(string(out), "print-a-secret-token") {
		t.Fatalf("kube token --help shows the environment's subject token command:\n%s", out)
	}
}

func isolateKubeState(t *testing.T) {
	t.Helper()

	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir+"/cache")
	t.Setenv("XDG_CONFIG_HOME", dir+"/.config")
	t.Setenv("KUBERNETES_EXEC_INFO", "")

	systemKnownHosts := sshaccess.SystemKnownHosts
	sshaccess.SystemKnownHosts = nil

	t.Cleanup(func() { sshaccess.SystemKnownHosts = systemKnownHosts })
}

func TestKubeTokenExchangesSubjectCommandTokenAndCachesIt(t *testing.T) {
	isolateKubeState(t)

	issuer := newFakeKubeIssuer(t, 3600)
	command := `test "$PANDA_SUBJECT_AUDIENCE" = "` + issuer.URL + `/" && echo session-jwt`
	args := []string{"--issuer", issuer.URL + "/", "--client-id", "example-client", "--audience", "kubernetes-a", "--subject-token-command", command}

	stdout, _ := runKubeTokenCommand(t, args...)
	if got := execCredentialToken(t, stdout); got != "cluster-token-1" {
		t.Fatalf("token = %q, want cluster-token-1", got)
	}

	exchanges := issuer.exchanged()
	if len(exchanges) != 1 {
		t.Fatalf("exchanges = %d, want 1", len(exchanges))
	}

	want := map[string]string{
		"client_id":          "example-client",
		"subject_token":      "session-jwt",
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
		"audience":           "kubernetes-a",
		"scope":              "openid",
	}
	for key, value := range want {
		if got := exchanges[0].Get(key); got != value {
			t.Errorf("exchange %s = %q, want %q", key, got, value)
		}
	}

	stdout, _ = runKubeTokenCommand(t, args...)
	if got := execCredentialToken(t, stdout); got != "cluster-token-1" || len(issuer.exchanged()) != 1 {
		t.Fatalf("second call should reuse the cached token, got %q after %d exchanges", got, len(issuer.exchanged()))
	}

	stdout, _ = runKubeTokenCommand(t, "--issuer", issuer.URL+"/", "--client-id", "example-client", "--audience", "kubernetes-b", "--subject-token-command", command)
	if got := execCredentialToken(t, stdout); got != "cluster-token-2" {
		t.Fatalf("another audience must not reuse the cached token, got %q", got)
	}
}

func TestKubeTokenExchangesAgainNearExpiry(t *testing.T) {
	isolateKubeState(t)

	issuer := newFakeKubeIssuer(t, 60)
	args := []string{"--issuer", issuer.URL, "--client-id", "example-client", "--audience", "kubernetes-a", "--subject-token-command", "echo session-jwt"}

	runKubeTokenCommand(t, args...)

	stdout, _ := runKubeTokenCommand(t, args...)
	if got := execCredentialToken(t, stdout); got != "cluster-token-2" {
		t.Fatalf("a token within the refresh buffer should be exchanged again, got %q", got)
	}
}

func TestKubeTokenFallsBackToDeviceLoginAndExchangesItsAccessToken(t *testing.T) {
	isolateKubeState(t)
	t.Setenv("PANDA_SUBJECT_TOKEN_COMMAND", "")

	issuer := newFakeKubeIssuer(t, 3600)

	stdout, stderr := runKubeTokenCommand(t, "--issuer", issuer.URL, "--client-id", "example-client", "--audience", "kubernetes-a")
	if got := execCredentialToken(t, stdout); got != "cluster-token-1" {
		t.Fatalf("token = %q, want cluster-token-1", got)
	}

	if !strings.Contains(stderr, issuer.URL+"/activate?code=123456") {
		t.Errorf("device prompt should show the verification URL on stderr, got %q", stderr)
	}

	exchange := issuer.exchanged()[0]
	if exchange.Get("subject_token") != "device-access-token" ||
		exchange.Get("subject_token_type") != "urn:ietf:params:oauth:token-type:access_token" {
		t.Fatalf("device login must be exchanged as its access token, got %q (%s)",
			exchange.Get("subject_token"), exchange.Get("subject_token_type"))
	}

	if strings.Contains(stdout, "device-") {
		t.Fatalf("stdout must hold only the cluster credential: %s", stdout)
	}
}
