package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOldCommandLinesRunTheirReplacements(t *testing.T) {
	for old, want := range map[string]string{
		"devnets":                                 "network list --devnets-only",
		"-o json devnet info hoodi":               "network get -o json hoodi",
		"cbt bounds hoodi":                        "cbt get-external-bounds hoodi",
		"cbt bounds hoodi db.t":                   "cbt get-external-bounds --id=db.t hoodi",
		"cbt external hoodi":                      "cbt list-external-models hoodi",
		"cbt external hoodi db.t":                 "cbt get-external-model hoodi db.t",
		"cbt coverage --at 5 hoodi db.t":          "cbt debug-coverage hoodi db.t 5",
		"ethnode exec-rpc hoodi lb eth_call [1]":  "ethnode execution-rpc --params=[1] hoodi lb eth_call",
		"ethnode peers hoodi lb":                  "ethnode get-peer-count hoodi lb",
		"tracoor states hoodi --count --root=0x1": "tracoor count-artifacts --state-root=0x1 hoodi beacon_state",
		"tracoor states hoodi --count --limit 5 --order=x --id y --node n": "tracoor count-artifacts --node n hoodi beacon_state",
		"cbt external hoodi db.t --database d":                             "cbt get-external-model hoodi db.t",
		"tracoor traces --order x hoodi":                                   "tracoor list-artifacts --order-by x hoodi execution_block_trace",
		"benchmarkoor link --suite abc":                                    "benchmarkoor link-suite abc",
		"benchmarkoor tests --suite abc":                                   "benchmarkoor query-test-stats --suite-hash abc",
		"devnets request d spamoor POST /x --data {}":                      "devnet request --method=POST --body {} d spamoor /x",
		"clickhouse query-raw ds -- --c":                                   "clickhouse query --output=json -- ds --c",
		"devnet request d spamoor /x --method POST":                        "devnet request d spamoor /x --method POST",
		"devnets --help":                                                   "devnets --help",
		"dora get-slot hoodi 1":                                            "dora get-slot hoodi 1",
		"spamoor my-devnet get-clients":                                    "spamoor my-devnet get-clients",
		"clickhouse query ds":                                              "clickhouse query ds",
		"getting-started":                                                  "--help",
	} {
		assert.Equal(t, want, strings.Join(currentArgs(strings.Fields(old)), " "), old)
	}

	for _, name := range oldNames {
		if name.new == "--help" {
			continue
		}

		path := strings.Fields(argumentPlace.ReplaceAllString(name.new, ""))
		cmd, _, err := rootCmd.Find(path[:2])
		require.NoError(t, err, name.old)
		assert.Equal(t, path[1], cmd.Name(), name.old)
	}
}
