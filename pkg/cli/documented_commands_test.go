package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/ethpandaops/panda/pkg/resource"
)

type documentedCommand struct {
	where string
	line  string
	// reference is true for a mention in running text, such as `panda ssh`,
	// which names a command without running it.
	reference bool
}

func TestEveryDocumentedCommandParses(t *testing.T) {
	var commands []documentedCommand

	for _, pattern := range []string{"../../README.md", "../../docs/*.md", "../../runbooks/*.md", "../../datasets/*/*.md"} {
		paths, err := filepath.Glob(pattern)
		require.NoError(t, err)

		for _, path := range paths {
			if base := filepath.Base(path); base == "AGENTS.md" || base == "CLAUDE.md" {
				continue
			}

			data, err := os.ReadFile(path)
			require.NoError(t, err)

			commands = append(commands, markdownCommands(path, string(data))...)
		}
	}

	for _, pattern := range []string{"../../modules/*/examples.yaml", "../../datasets/*/examples.yaml"} {
		paths, err := filepath.Glob(pattern)
		require.NoError(t, err)

		for _, path := range paths {
			commands = append(commands, exampleCommands(t, path)...)
		}
	}

	guides := resource.NewRegistry(logrus.New())
	resource.RegisterGettingStartedResources(logrus.New(), guides)

	guide, _, err := guides.Read(context.Background(), "panda://getting-started")
	require.NoError(t, err)

	commands = append(commands, markdownCommands("panda://getting-started", guide)...)
	commands = append(commands, helpCommands(rootCmd)...)

	require.Greater(t, len(commands), 300, "the extractor found too few commands to be reading the docs")

	for _, c := range commands {
		if err := checkDocumentedCommand(c.line, c.reference); err != nil {
			t.Errorf("%s: %s\n  %v", c.where, c.line, err)
		}
	}
}

func TestDocumentedCommandCheckCatchesWhatDoesNotParse(t *testing.T) {
	for line, want := range map[string]string{
		"panda dora epochz hoodi 100":                      "not a command",
		"panda dora epoch hoodi":                           "accepts 2 arg",
		"panda dora validators hoodi --limt 20":            "unknown flag: --limt",
		"panda dora validators hoodi --limit twenty":       "invalid argument",
		"panda clickhouse query <datasource> \"<SQL>\" -x": "unknown shorthand flag",
		"panda nonsense":                                   "unknown command",
		"panda forky nodes mainnet --epoch $((e + 1)) x":   "accepts 1 arg",
		"panda cbt coverage {network}.<table> --at-x 1":    "unknown flag: --at-x",
	} {
		err := checkDocumentedCommand(line, false)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, want an error containing %q", line, err, want)
		}
	}

	for _, line := range []string{
		"panda dora epoch <network> <epoch>",
		"panda clickhouse query <datasource> \"SELECT 1\" --json",
		"panda ethnode finality <network> <instance> [state-id]",
		"panda spamoor hegota-devnet-0 get-spammer-list",
		"panda <command> --help",
		"panda dora overview sepolia --json | jq '.current_epoch'",
		"panda cbt coverage <network> <id> --at <position>",
		"panda forky nodes mainnet --epoch \"$epoch\"",
		"panda dora slot sepolia $((current_slot - 10)) | jq .slot",
		"panda kube setup [--cluster NAME]... [--no-browser]",
		"panda auth ...",
		"panda cbt coverage {network} {network}.<table> --at <position>",
	} {
		if err := checkDocumentedCommand(line, false); err != nil {
			t.Errorf("%s = %v, want it to parse", line, err)
		}
	}

	if err := checkDocumentedCommand("panda ssh cert", true); err != nil {
		t.Errorf("a mention of panda ssh cert = %v, want it to name a command", err)
	}

	if err := checkDocumentedCommand("panda ssh cert", false); err == nil {
		t.Error("running panda ssh cert without a host parses, want an argument error")
	}

	if err := checkDocumentedCommand("panda dora validatorz", true); err == nil {
		t.Error("a mention of panda dora validatorz parses, want it to name no command")
	}
}

var (
	shellFences  = []string{"", "bash", "sh", "shell", "console", "zsh"}
	shellComment = regexp.MustCompile(`(^|\s)#\s.*$`)
	inlineCode   = regexp.MustCompile("`([^`\n]+)`")
	quotedInline = regexp.MustCompile(`'(panda [^'\n]+)'`)
	commandStart = regexp.MustCompile(`(?:^|[\s(|;&])panda(?:\s|$)`)
	synopsis     = regexp.MustCompile(`^panda (--?)?[a-z][a-z0-9-]*(\s|$)`)
	continuation = regexp.MustCompile(`\\\n\s*`)
	helpColumn   = regexp.MustCompile(`\S {2,}\S.*$`)
)

func markdownCommands(where, text string) []documentedCommand {
	var (
		found  []documentedCommand
		fenced bool
		shell  bool
		block  []string
	)

	for i, line := range strings.Split(text, "\n") {
		if fence, ok := strings.CutPrefix(strings.TrimSpace(line), "```"); ok {
			if fenced {
				found = append(found, codeCommands(where, block, false)...)
			}

			fenced, shell, block = !fenced, slices.Contains(shellFences, strings.TrimSpace(fence)), nil

			continue
		}

		if fenced {
			if shell || synopsis.MatchString(strings.TrimSpace(line)) {
				block = append(block, line)
			}

			continue
		}

		for _, m := range inlineCode.FindAllStringSubmatch(line, -1) {
			found = append(found, codeCommands(fmt.Sprintf("%s:%d", where, i+1), []string{m[1]}, true)...)
		}
	}

	return found
}

func exampleCommands(t *testing.T, path string) []documentedCommand {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	var categories map[string]struct {
		Examples []struct {
			Name  string `yaml:"name"`
			Query string `yaml:"query"`
		} `yaml:"examples"`
	}

	require.NoError(t, yaml.Unmarshal(data, &categories), path)

	var found []documentedCommand

	for name, category := range categories {
		for _, example := range category.Examples {
			found = append(found, codeCommands(fmt.Sprintf("%s %s %q", path, name, example.Name), strings.Split(example.Query, "\n"), false)...)
		}
	}

	return found
}

func helpCommands(cmd *cobra.Command) []documentedCommand {
	where := "help of " + cmd.CommandPath()

	var found []documentedCommand

	for _, text := range []string{cmd.Long, cmd.Example} {
		var block, mentions []string

		continued := false

		for _, line := range strings.Split(text, "\n") {
			indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
			if continued || (indented && commandStart.MatchString(line)) {
				block = append(block, cutHelpColumn(line))
				continued = strings.HasSuffix(line, "\\")

				continue
			}

			for _, m := range quotedInline.FindAllStringSubmatch(line, -1) {
				mentions = append(mentions, m[1])
			}

			for _, m := range inlineCode.FindAllStringSubmatch(line, -1) {
				mentions = append(mentions, m[1])
			}
		}

		found = append(found, codeCommands(where, block, false)...)
		found = append(found, codeCommands(where, mentions, true)...)
	}

	for _, sub := range cmd.Commands() {
		found = append(found, helpCommands(sub)...)
	}

	return found
}

// cutHelpColumn drops the description help text aligns in a column after a
// command, two or more spaces after it.
func cutHelpColumn(line string) string {
	indent := len(line) - len(strings.TrimLeft(line, " \t"))
	if loc := helpColumn.FindStringIndex(line[indent:]); loc != nil {
		return line[:indent+loc[0]+1]
	}

	return line
}

func codeCommands(where string, lines []string, reference bool) []documentedCommand {
	var found []documentedCommand

	joined := continuation.ReplaceAllString(strings.Join(lines, "\n"), " ")

	for _, line := range strings.Split(joined, "\n") {
		line = strings.TrimSpace(shellComment.ReplaceAllString(line, ""))
		if strings.HasPrefix(line, "//") || strings.HasPrefix(line, "--") {
			continue
		}

		for _, loc := range commandStart.FindAllStringIndex(line, -1) {
			start := loc[0] + strings.Index(line[loc[0]:loc[1]], "panda")
			found = append(found, documentedCommand{where: where, line: line[start:], reference: reference})
		}
	}

	return found
}

// checkDocumentedCommand parses line as a shell command line starting with
// panda and checks that it names a command, its flags exist and take the values
// given, and its positional arguments fit. A <placeholder>, $variable or
// [optional] word counts as one argument or flag value; a placeholder where a
// subcommand goes stands for any of them. A reference only has to name a
// command.
func checkDocumentedCommand(line string, reference bool) error {
	words := shellWords(line)[1:]

	bindDevnetNetwork(words)

	cmd, rest, err := rootCmd.Find(words)
	if err != nil {
		if len(words) > 0 && isPlaceholder(words[0]) {
			return nil
		}

		return err
	}

	if cmd.DisableFlagParsing {
		return nil
	}

	flags := pflag.NewFlagSet(cmd.CommandPath(), pflag.ContinueOnError)
	flags.SetOutput(nopWriter{})

	for _, set := range []*pflag.FlagSet{cmd.LocalFlags(), cmd.InheritedFlags()} {
		set.VisitAll(func(f *pflag.Flag) {
			if flags.Lookup(f.Name) == nil {
				flags.AddFlag(freshFlag(f))
			}
		})
	}

	if flags.Lookup("help") == nil {
		shorthand := "h"
		if flags.ShorthandLookup("h") != nil {
			shorthand = ""
		}

		flags.BoolP("help", shorthand, false, "")
	}

	if err := flags.Parse(rest); err != nil {
		return err
	}

	positional := flags.Args()

	if reference && len(positional) == 0 {
		return nil
	}

	if !cmd.Runnable() || cmd.Annotations[devnetNetworkLevel] != "" {
		if len(positional) == 0 || (cmd.HasSubCommands() && isPlaceholder(positional[0])) {
			return nil
		}

		return fmt.Errorf("%q is not a command of %s", positional[0], cmd.CommandPath())
	}

	return cmd.ValidateArgs(positional)
}

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }

func freshFlag(f *pflag.Flag) *pflag.Flag {
	fresh := *f
	fresh.Value = placeholderValue{freshValue(f.Value)}
	fresh.Changed = false

	return &fresh
}

type placeholderValue struct{ pflag.Value }

func (v placeholderValue) Set(s string) error {
	if isPlaceholder(s) || strings.HasPrefix(s, "$") {
		return nil
	}

	return v.Value.Set(s)
}

func freshValue(v pflag.Value) pflag.Value {
	set := pflag.NewFlagSet("", pflag.ContinueOnError)

	switch v.Type() {
	case "bool":
		set.Bool("v", false, "")
	case "int":
		set.Int("v", 0, "")
	case "int64":
		set.Int64("v", 0, "")
	case "uint64":
		set.Uint64("v", 0, "")
	case "uint":
		set.Uint("v", 0, "")
	case "float64":
		set.Float64("v", 0, "")
	case "duration":
		set.Duration("v", 0, "")
	case "stringSlice":
		set.StringSlice("v", nil, "")
	case "stringArray":
		set.StringArray("v", nil, "")
	case "stringToString":
		set.StringToString("v", nil, "")
	case "count":
		set.Count("v", "")
	default:
		set.String("v", "", "")
	}

	return set.Lookup("v").Value
}

func isPlaceholder(word string) bool {
	return word == "..." || strings.HasPrefix(word, "$") || (strings.HasPrefix(word, "<") && strings.HasSuffix(word, ">"))
}

// shellWords splits line the way a shell would, up to the end of the panda
// command: a pipe, redirect, ; or &, a closing parenthesis, or a comment. A
// $( ) substitution and a <placeholder> are one word even with spaces in them,
// and [optional]... loses its brackets and ellipsis.
func shellWords(line string) []string {
	var (
		words []string
		word  strings.Builder
		in    bool
	)

	flush := func() {
		if in {
			w := strings.TrimSuffix(word.String(), ",")
			if w != "..." {
				w = strings.TrimSuffix(w, "...")
			}

			words = append(words, strings.Trim(w, "[]"))
		}

		word.Reset()

		in = false
	}

	for i := 0; i < len(line); i++ {
		c := line[i]

		switch {
		case c == ' ' || c == '\t':
			ends := in && strings.HasSuffix(word.String(), ",")
			flush()

			if ends {
				return words
			}
		case strings.IndexByte("|;&)>", c) >= 0, c == '#' && !in, c == '2' && !in && strings.HasPrefix(line[i:], "2>"):
			flush()

			return words
		case c == '$' && strings.HasPrefix(line[i:], "$("):
			in = true
			depth := 0

			for ; i < len(line); i++ {
				word.WriteByte(line[i])

				switch line[i] {
				case '(':
					depth++
				case ')':
					depth--
				}

				if depth == 0 && line[i] == ')' {
					break
				}
			}
		case c == '\'':
			in = true
			end := strings.IndexByte(line[i+1:], '\'')
			if end < 0 {
				end = len(line) - i - 1
			}

			word.WriteString(line[i+1 : i+1+end])
			i += end + 1
		case c == '"':
			in = true

			for i++; i < len(line) && line[i] != '"'; i++ {
				if line[i] == '\\' && i+1 < len(line) {
					i++
				}

				word.WriteByte(line[i])
			}
		case c == '<' && i+1 < len(line) && line[i+1] != ' ':
			in = true
			end := strings.IndexByte(line[i:], '>')
			if end < 0 {
				end = len(line) - i - 1
			}

			word.WriteString(line[i : i+end+1])
			i += end
		default:
			in = true

			word.WriteByte(c)
		}
	}

	flush()

	return words
}
