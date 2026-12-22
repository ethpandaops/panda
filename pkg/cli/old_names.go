package cli

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// oldName maps a command line from before commands were generated to the one
// that replaced it. $1 is the first argument after the name; an old line that
// names arguments or a flag matches only when they are given. The flag is
// dropped; when it is named with =, its value becomes the last argument. A flag
// renamed to nothing was ignored and is dropped. The first match wins. New operations do not belong here.
type oldName struct {
	old, new string
	flags    map[string]string
}

var (
	forkyFlags       = map[string]string{"client": "consensus-client", "label": "labels"}
	benchmarkFlags   = map[string]string{"filter": "filters", "suite": "suite-hash", "run": "run-id", "test": "test-name"}
	beaconStateFlags = map[string]string{"order": "order-by", "implementation": "beacon-implementation", "root": "state-root"}
	beaconBlockFlags = map[string]string{"order": "order-by", "implementation": "beacon-implementation", "root": "block-root"}
	executionFlags   = map[string]string{"order": "order-by", "implementation": "execution-implementation", "extra-data": "block-extra-data"}
)

var oldNames = []oldName{
	{"benchmarkoor block-logs", "benchmarkoor query-block-logs", benchmarkFlags},
	{"benchmarkoor datasources", "datasources list --type=benchmarkoor", nil},
	{"benchmarkoor link --suite", "benchmarkoor link-suite", nil},
	{"benchmarkoor link", "benchmarkoor link-run", nil},
	{"benchmarkoor live", "benchmarkoor list-live-runs", nil},
	{"benchmarkoor runs", "benchmarkoor list-runs", benchmarkFlags},
	{"benchmarkoor suites", "benchmarkoor list-suites", benchmarkFlags},
	{"benchmarkoor tests", "benchmarkoor query-test-stats", benchmarkFlags},
	{"block-archive download", "block-archive download-ssz", nil},
	{"block-archive get", "block-archive get-block-json", nil},
	{"block-archive networks --all", "block-archive list-networks", nil},
	{"block-archive networks", "block-archive list-networks --active", nil},
	{"cbt bounds", "cbt get-external-bounds $1 --id=$2", nil},
	{"cbt coverage --at=", "cbt debug-coverage", nil},
	{"cbt coverage", "cbt get-transformation-coverage $1 --id=$2", nil},
	{"cbt external $1 $2", "cbt get-external-model", map[string]string{"database": ""}},
	{"cbt external", "cbt list-external-models", nil},
	{"cbt intervals", "cbt get-interval-types", nil},
	{"cbt link", "cbt link-model", nil},
	{"cbt runs", "cbt get-scheduled-runs $1 --id=$2", nil},
	{"clickhouse list-datasources", "datasources list --type=clickhouse", nil},
	{"clickhouse query-raw", "clickhouse query --output=json", nil},
	{"clickhouse $1 $2", "clickhouse query", nil},
	{"datasources --details", "datasources list", nil},
	{"devnet clients", "network get", nil},
	{"devnet endpoints", "network get", nil},
	{"devnet forks", "network get", nil},
	{"devnet info", "network get", nil},
	{"devnet list", "network list --devnets-only", nil},
	{"devnet request $1 $2 $3 $4", "devnet request $1 $2 $4 --method=$3", map[string]string{"data": "body"}},
	{"devnet services", "devnet list-networks", nil},
	{"devnet", "network list --devnets-only", nil},
	{"dora overview", "dora get-network-overview", nil},
	{"ethnode block-number", "ethnode eth-block-number", nil},
	{"ethnode exec-rpc", "ethnode execution-rpc $1 $2 $3 --params=$4", nil},
	{"ethnode finality", "ethnode get-finality-checkpoints", nil},
	{"ethnode header", "ethnode get-beacon-headers $1 $2 --slot=$3", nil},
	{"ethnode health", "ethnode get-node-health", nil},
	{"ethnode list-datasources", "datasources list --type=ethnode", nil},
	{"ethnode peers", "ethnode get-peer-count", nil},
	{"ethnode syncing", "ethnode get-node-syncing", nil},
	{"ethnode version", "ethnode get-node-version", nil},
	{"forky epochs", "forky list-epochs", forkyFlags},
	{"forky frames", "forky list-frames", forkyFlags},
	{"forky labels", "forky list-labels", forkyFlags},
	{"forky nodes", "forky list-nodes", forkyFlags},
	{"forky slots", "forky list-slots", forkyFlags},
	{"getting-started", "--help", nil},
	{"network --devnets", "network list --devnets-only", nil},
	{"network clients", "network get", nil},
	{"network endpoints", "network get", nil},
	{"network forks", "network get", nil},
	{"network info", "network get", nil},
	{"prometheus list-datasources", "datasources list --type=prometheus", nil},
	{"resources get", "resources read", nil},
	{"resources $1", "resources read", nil},
	{"tracoor bad-blobs --count", "tracoor count-artifacts $1 beacon_bad_blob", uncounted(beaconBlockFlags)},
	{"tracoor bad-blobs", "tracoor list-artifacts $1 beacon_bad_blob", beaconBlockFlags},
	{"tracoor bad-blocks --count", "tracoor count-artifacts $1 beacon_bad_block", uncounted(beaconBlockFlags)},
	{"tracoor bad-blocks", "tracoor list-artifacts $1 beacon_bad_block", beaconBlockFlags},
	{"tracoor bad-execution-blocks --count", "tracoor count-artifacts $1 execution_bad_block", uncounted(executionFlags)},
	{"tracoor bad-execution-blocks", "tracoor list-artifacts $1 execution_bad_block", executionFlags},
	{"tracoor blocks --count", "tracoor count-artifacts $1 beacon_block", uncounted(beaconBlockFlags)},
	{"tracoor blocks", "tracoor list-artifacts $1 beacon_block", beaconBlockFlags},
	{"tracoor link", "tracoor link-artifact $1 $2 --id=$3", nil},
	{"tracoor states --count", "tracoor count-artifacts $1 beacon_state", uncounted(beaconStateFlags)},
	{"tracoor states", "tracoor list-artifacts $1 beacon_state", beaconStateFlags},
	{"tracoor traces --count", "tracoor count-artifacts $1 execution_block_trace", uncounted(executionFlags)},
	{"tracoor traces", "tracoor list-artifacts $1 execution_block_trace", executionFlags},
	{"tracoor unique", "tracoor list-unique-values", nil},
	{"tracoor url", "tracoor download-url", nil},
	{"workflows status", "workflows run-status", nil},
}

func uncounted(flags map[string]string) map[string]string {
	flags = maps.Clone(flags)
	for _, name := range []string{"limit", "offset", "order", "id"} {
		flags[name] = ""
	}

	return flags
}

var argumentPlace = regexp.MustCompile(`\$(\d)$`)

// currentArgs returns the command line that replaced an old one, or args.
func currentArgs(args []string) []string {
	for _, name := range oldNames {
		if current, ok := name.rewrite(args); ok {
			return current
		}
	}

	return args
}

func (n oldName) rewrite(args []string) ([]string, bool) {
	var path, switches []string

	places, valued := 0, ""

	for _, word := range strings.Fields(n.old) {
		switch {
		case strings.HasPrefix(word, "$"):
			places++
		case strings.HasSuffix(word, "="):
			valued = word
		case strings.HasPrefix(word, "--"):
			switches = append(switches, word)
		default:
			path = append(path, word)
		}
	}

	words, flags, terminated := splitArgs(args, switches)
	if len(words) < len(path)+places || !slices.Equal(append([]string{groupName(words[0])}, words[1:len(path)]...), path) {
		return nil, false
	}

	words = words[len(path):]

	if cmd, rest, err := rootCmd.Find(path); err == nil && len(rest) == 0 {
		if hasFlag(flags, "-h") || hasFlag(flags, "--help") || (len(words) > 0 && hasCommand(cmd, words[0])) {
			return nil, false
		}
	}

	for _, flag := range switches {
		if !hasFlag(flags, flag) {
			return nil, false
		}
	}

	if valued != "" {
		i := slices.IndexFunc(flags, func(flag []string) bool { return strings.HasPrefix(flag[0]+"=", valued) })
		if i < 0 {
			return nil, false
		}

		_, value, _ := strings.Cut(strings.Join(flags[i], "="), "=")
		words = append(slices.Clone(words), value)
		flags = slices.Delete(flags, i, i+1)
	}

	var command, positional []string

	used := 0

	for _, word := range strings.Fields(n.new) {
		if place := argumentPlace.FindStringSubmatch(word); place != nil {
			i, _ := strconv.Atoi(place[1])
			used = max(used, i)

			if i > len(words) {
				continue
			}

			if word == place[0] {
				positional = append(positional, words[i-1])

				continue
			}

			word = strings.TrimSuffix(word, place[0]) + words[i-1]
		}

		switch {
		case strings.HasPrefix(word, "--"):
			flags = append([][]string{{word}}, flags...)
		case used > 0:
			positional = append(positional, word)
		default:
			command = append(command, word)
		}
	}

	for _, flag := range flags {
		name, value, hasValue := strings.Cut(flag[0], "=")
		if slices.Contains(switches, name) {
			continue
		}

		if renamed, ok := n.flags[strings.TrimPrefix(name, "--")]; ok {
			if renamed == "" {
				continue
			}

			name = "--" + renamed
		}

		if hasValue {
			name += "=" + value
		}

		command = append(append(command, name), flag[1:]...)
	}

	if terminated {
		command = append(command, "--")
	}

	if used < len(words) {
		positional = append(positional, words[used:]...)
	}

	return append(command, positional...), true
}

// splitArgs separates the words of a command line from its flags, each with its
// value. Only switches, --json and --help take none.
func splitArgs(args, switches []string) (words []string, flags [][]string, terminated bool) {
	switches = append([]string{"--json", "--help", "-h"}, switches...)

	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch {
		case arg == "--":
			return append(words, args[i+1:]...), flags, true
		case len(arg) < 2 || arg[0] != '-':
			words = append(words, arg)
		case strings.Contains(arg, "=") || slices.Contains(switches, arg) || (arg[1] != '-' && len(arg) > 2) || i+1 == len(args):
			flags = append(flags, []string{arg})
		default:
			flags = append(flags, args[i:i+2])
			i++
		}
	}

	return words, flags, false
}

func hasFlag(flags [][]string, name string) bool {
	return slices.ContainsFunc(flags, func(flag []string) bool { return flag[0] == name })
}

func groupName(word string) string {
	for _, cmd := range rootCmd.Commands() {
		if cmd.HasAlias(word) {
			return cmd.Name()
		}
	}

	return word
}

func hasCommand(group *cobra.Command, name string) bool {
	return slices.ContainsFunc(group.Commands(), func(cmd *cobra.Command) bool { return cmd.Name() == name || cmd.HasAlias(name) })
}
