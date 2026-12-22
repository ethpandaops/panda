package kubectl

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseRebuildsTheCommandItChecked(t *testing.T) {
	t.Parallel()

	for line, want := range map[string]string{
		"get pods -n web -o wide":                     "get --namespace=web --output=wide -- pods",
		"kubectl get po,svc -A --no-headers":          "get --all-namespaces=true --no-headers=true -- po,svc",
		"get pods -nweb -lapp=x -L a -L b":            "get --namespace=web --label-columns=a --label-columns=b --selector=app=x -- pods",
		"get pod web-1 -o jsonpath={.spec}":           "get --output=jsonpath={.spec} -- pod web-1",
		"get pods -- --server=https://evil.example":   "get -- pods --server=https://evil.example",
		"logs deploy/web -c app --tail 5 -p":          "logs --container=app --previous=true --tail=5 -- deploy/web",
		"top pods -A --sort-by cpu":                   "top pod --all-namespaces=true --sort-by=cpu --",
		"auth can-i list secrets":                     "auth can-i -- list secrets",
		"delete pod web-1 --grace-period=-1 --now":    "delete --grace-period=-1 --now=true -- pod web-1",
		"exec -n web web-1 -c app -- ls -la --server": "exec --namespace=web --container=app web-1 -- ls -la --server",
	} {
		command, err := Parse(strings.Fields(line))
		require.NoError(t, err, line)
		assert.Equal(t, strings.Fields(want), command.Args(), line)
		assert.Equal(t, strings.HasPrefix(want, "exec") || strings.HasPrefix(want, "delete"), command.Changes, line)
	}
}

func TestParseRefusesWhatReachesPastTheCluster(t *testing.T) {
	t.Parallel()

	for _, line := range []string{
		"", "kubectl", "apply -f x.yaml", "config view --raw", "cp web-1:/a b", "port-forward web-1 80", "proxy", "edit pod x",
		"debug web-1", "run x --image=y", "plugin list", "diff -f x", "attach web-1", "top", "auth reconcile -f x", "-n web get pods",
		"get pods -o jsonpath-file=/etc/passwd", "get pods -o go-template-file=/etc/passwd", "get pods -o custom-columns-file=/etc/passwd",
		"get pods -o templatefile=/etc/passwd", "get pods -o wide -o jsonpath-file=/etc/passwd",
		"exec web-1 ls", "exec web-1 --", "exec -- ls", "exec web-1 extra -- ls", "exec ../web -- ls", "exec - -- ls",
	} {
		_, err := Parse(strings.Fields(line))
		assert.Error(t, err, line)
	}

	unsafe := []string{
		"-f=/etc/passwd", "--filename=/etc/passwd", "-k=/etc", "--kustomize=/etc", "--raw=/", "--template=/etc/passwd", "-w", "--watch-only", "--follow",
		"--server=https://evil.example", "-s=https://evil.example", "--token=x", "--kubeconfig=/etc/passwd", "--kuberc=/etc/passwd", "--context=x", "--cluster=x", "--user=x",
		"--username=x", "--password=x", "--client-key=/etc/passwd", "--client-certificate=/etc/passwd", "--certificate-authority=/etc/passwd",
		"--insecure-skip-tls-verify", "--insecure-skip-tls-verify-backend", "--tls-server-name=x", "--as=x", "--as-group=x", "--as-uid=x", "--as-user-extra=x", "--cache-dir=/tmp",
		"--profile=cpu", "--profile-output=/tmp/x", "-v=9", "--v=9", "--vmodule=x=9", "--request-timeout=0", "-i", "-t", "--stdin", "--tty",
	}

	for name := range verbs {
		for _, flag := range unsafe {
			if flag == "-w" && name == "rollout status" {
				continue
			}

			_, err := Parse(slices.Concat(strings.Fields(name), []string{flag, "web-1", "--", "ls"}))
			assert.Error(t, err, "%s %s", name, flag)
		}
	}
}
